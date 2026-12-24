//go:build (darwin && cgo) || windows || linux

package tray

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/systray"

	"masamong/internal/launcher"
)

//go:embed icons/normal.png
var iconNormal []byte

//go:embed icons/warn.png
var iconWarn []byte

//go:embed icons/paused.png
var iconPaused []byte

//go:embed icons/error.png
var iconError []byte

//go:embed icons/app-32.png
var iconApp []byte

// Supported reports whether this build can show an icon in this session.
func Supported() bool { return launcher.DesktopSession() }

// ErrRunning means another tray already serves this data folder.
var ErrRunning = errors.New("the Masamong icon is already running")

// programGoneAfter is how long the program file must stay missing before the icon closes itself.
const programGoneAfter = 10 * time.Second

// runningProgram is the resolved path of this program; empty when it cannot be read.
func runningProgram() string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		return resolved
	}
	return self
}

// goneProgram says whether the icon should close: the program file is missing at this look and was
// already missing at first (zero when the earlier look saw it). It returns when the missing file was
// first seen, for the next look. Two looks at least ten seconds apart keep an update that replaces the
// file by a rename from ending the icon.
func goneProgram(first, now time.Time, exists bool) (gone bool, next time.Time) {
	if exists {
		return false, time.Time{}
	}
	if first.IsZero() {
		return false, now
	}
	return now.Sub(first) >= programGoneAfter, first
}

// Run shows the icon until the operator quits it. It starts the service when it is not running.
func Run(ctx context.Context, o Options) error {
	lock, err := launcher.AcquireNamedLock(o.DataRoot, "tray.lock")
	if err != nil {
		return ErrRunning
	}
	defer lock.Release()
	if o.Lang == "" {
		o.Lang = SystemLang()
	}
	program := ""
	if runtime.GOOS != "windows" { // a running program cannot be deleted there
		program = runningProgram()
	}
	t := &trayApp{o: o, tx: texts(o.Lang), ctx: ctx, program: program}
	systray.Run(t.ready, func() {})
	return nil
}

// state is what the icon shows.
type state int

const (
	stateDown      state = iota
	stateBusy            // the service holds its data folder, but its console does not answer: it starts or ends
	stateOK              // running and answering
	stateSetup           // running, but the first-run setup is not finished
	statePaused          // running with every reply paused
	stateNoConsole       // running with its console turned off: the icon can neither open nor ask it anything
)

type trayApp struct {
	o   Options
	tx  map[string]string
	ctx context.Context

	program        string    // resolved path of the running program, checked for a clean removal
	programMissing time.Time // when that file was first seen missing

	mu      sync.Mutex // ensure/refresh run on their own goroutines
	client  *launcher.Client
	bind    string
	paused  bool
	opening atomic.Bool // a click on "open" waits for the console, which can take minutes while the service starts

	status, open, pause, restart, autostart, stop, quit *systray.MenuItem
}

func (t *trayApp) s(k string) string {
	if v := t.tx["tray."+k]; v != "" {
		return v
	}
	return k
}

func icoFromPNG(png []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, []uint16{0, 1, 1})
	b.Write([]byte{32, 32, 0, 0})
	_ = binary.Write(&b, binary.LittleEndian, []uint16{1, 32})
	_ = binary.Write(&b, binary.LittleEndian, []uint32{uint32(len(png)), 22})
	b.Write(png)
	return b.Bytes()
}

// setIcon picks the state icon. macOS draws the monochrome template set; Windows and Linux trays show
// the app icon and carry the state in the status line and tooltip.
func (t *trayApp) setIcon(st state) {
	switch runtime.GOOS {
	case "darwin":
		icon := map[state][]byte{stateOK: iconNormal, stateBusy: iconNormal, stateNoConsole: iconNormal, statePaused: iconPaused, stateDown: iconError, stateSetup: iconWarn}[st]
		systray.SetTemplateIcon(icon, icon)
	case "windows":
		systray.SetIcon(icoFromPNG(iconApp))
	default:
		systray.SetIcon(iconApp)
	}
}

func (t *trayApp) ready() {
	t.setIcon(stateOK)
	systray.SetTooltip(t.s("tooltip"))
	t.status = systray.AddMenuItem(t.s("starting"), "")
	t.status.Disable()
	systray.AddSeparator()
	t.open = systray.AddMenuItem(t.s("open"), "")
	t.pause = systray.AddMenuItem(t.s("pause"), "")
	t.restart = systray.AddMenuItem(t.s("restart"), "")
	systray.AddSeparator()
	t.autostart = systray.AddMenuItemCheckbox(t.s("autostart"), "", launcher.AutostartStatus(t.o.DataRoot).Enabled)
	systray.AddSeparator()
	t.stop = systray.AddMenuItem(t.s("stop"), "")
	t.quit = systray.AddMenuItem(t.s("quit"), "")
	go t.ensure(false)
	go t.loop()
}

// openOptions is how the icon opens the console. Token is what lets Open prove the recorded address is this
// data folder's console before it builds a sign-in link for it.
func (t *trayApp) openOptions(browser bool) launcher.Options {
	return launcher.Options{DataRoot: t.o.DataRoot, Locale: t.o.Lang, NoBrowser: !browser, OnceURL: t.o.OnceURL, Token: t.o.Token}
}

// ensure starts (or finds) the service; browser=true also opens the console.
func (t *trayApp) ensure(browser bool) {
	res, err := launcher.Open(t.ctx, t.openOptions(browser))
	if err != nil {
		t.show(t.silent())
		return
	}
	t.mu.Lock()
	t.bind = res.Bind
	if tok, err := t.o.Token(); err == nil {
		t.client = t.newClient(res.Bind, tok)
	}
	t.mu.Unlock()
	t.refresh()
}

// conn returns the current console connection, finding a running service when there is none yet.
func (t *trayApp) conn() (string, *launcher.Client) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.bind == "" {
		if info, ok := launcher.ReadInfo(t.o.DataRoot); ok {
			t.bind = info.Bind
			if tok, err := t.o.Token(); err == nil {
				t.client = t.newClient(info.Bind, tok)
			}
		}
	}
	return t.bind, t.client
}

// newClient connects the icon to the console. It reads the token file again before each sign-in, so
// the icon keeps working after the token is re-issued (from the console or `masamong admin token
// rotate`), and while this folder's daemon is starting it waits for the fresh daemon.json.
func (t *trayApp) newClient(bind, token string) *launcher.Client {
	c := launcher.NewClient(bind, token)
	c.Via, c.DataRoot, c.Reload = "tray", t.o.DataRoot, t.o.Token
	return c
}

// silent is the state of a service whose console does not answer. After an update or a restore it can be starting
// for minutes, and it can run with its console turned off: shown as stopped, somebody would start it again or end it
// by force.
func (t *trayApp) silent() state {
	if _, off := launcher.WithoutConsole(t.o.DataRoot); off {
		return stateNoConsole
	}
	if launcher.MayBeStarting(t.o.DataRoot) {
		return stateBusy
	}
	return stateDown
}

func (t *trayApp) refresh() {
	bind, client := t.conn()
	if bind == "" || client == nil {
		t.show(t.silent())
		return
	}
	h, err := launcher.Health(t.ctx, bind)
	if err != nil {
		t.show(t.silent())
		return
	}
	if h["ready"] == false {
		t.show(stateSetup)
		return
	}
	out, err := client.ActionPoll(t.ctx, "runtime.status", nil)
	if err == nil {
		if p, ok := out["pause"].(map[string]any); ok && p["all"] == true {
			t.show(statePaused)
			return
		}
	}
	t.show(stateOK)
}

func (t *trayApp) show(st state) {
	t.mu.Lock()
	t.paused = st == statePaused
	if st == stateDown || st == stateBusy || st == stateNoConsole {
		t.bind, t.client = "", nil
	}
	t.mu.Unlock()
	t.setIcon(st)
	if st == stateNoConsole {
		t.open.Disable()
	} else {
		t.open.Enable()
	}
	switch st {
	case stateDown, stateBusy, stateNoConsole:
		switch st {
		case stateDown:
			t.status.SetTitle(t.s("down"))
			t.open.SetTitle(t.s("start"))
		case stateBusy:
			t.status.SetTitle(t.s("busy"))
			t.open.SetTitle(t.s("open"))
		default:
			t.status.SetTitle(t.s("no_console"))
			t.open.SetTitle(t.s("open"))
		}
		t.pause.Disable()
		t.restart.Disable()
		t.stop.Disable()
		return
	case stateSetup:
		t.status.SetTitle(t.s("setup"))
		t.pause.Disable()
	case statePaused:
		t.status.SetTitle(t.s("paused"))
		t.pause.SetTitle(t.s("resume"))
		t.pause.Enable()
	default:
		t.status.SetTitle(t.s("running"))
		t.pause.SetTitle(t.s("pause"))
		t.pause.Enable()
	}
	t.open.SetTitle(t.s("open"))
	t.restart.Enable()
	t.stop.Enable()
}

func (t *trayApp) loop() {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-t.ctx.Done():
			systray.Quit()
			return
		case <-tick.C:
			if t.program != "" {
				_, err := os.Stat(t.program)
				var gone bool
				gone, t.programMissing = goneProgram(t.programMissing, time.Now(), !errors.Is(err, os.ErrNotExist))
				if gone {
					systray.Quit()
					return
				}
			}
			go t.refresh()
		case <-t.open.ClickedCh:
			if t.opening.CompareAndSwap(false, true) { // further clicks would each open a page of their own at the end
				go func() {
					defer t.opening.Store(false)
					t.ensure(true)
				}()
			}
		case <-t.pause.ClickedCh:
			_, client := t.conn()
			t.mu.Lock()
			paused := t.paused
			t.mu.Unlock()
			if client != nil {
				go func() {
					_, _ = client.Action(t.ctx, "runtime.pause", map[string]any{"scope": "all", "paused": !paused})
					t.refresh()
				}()
			}
		case <-t.restart.ClickedCh:
			if _, client := t.conn(); client != nil {
				t.status.SetTitle(t.s("restarting"))
				go func() {
					_, _ = client.Action(t.ctx, "runtime.restart", nil)
					time.Sleep(3 * time.Second)
					t.refresh()
				}()
			}
		case <-t.autostart.ClickedCh:
			st, err := launcher.SetAutostart(t.o.DataRoot, !t.autostart.Checked())
			if err == nil && st.Enabled {
				t.autostart.Check()
			} else {
				t.autostart.Uncheck()
			}
		case <-t.stop.ClickedCh:
			go func() {
				if tok, err := t.o.Token(); err == nil {
					_, _ = launcher.Stop(t.ctx, t.o.DataRoot, tok, "tray")
				}
				t.show(t.silent())
			}()
		case <-t.quit.ClickedCh:
			// closes only the icon: the service keeps running (Stop Masamong ends it)
			systray.Quit()
			return
		}
	}
}
