// masamongd is the long-running daemon: it owns the instance store (SQLite or
// optional TiDB/MySQL protocol), serves the embedded admin console (unless built
// with -tags noweb), and keeps the Discord gateway open when configured.
//
// One daemon owns a data folder (daemon.lock). It records its console address in daemon.json so the
// launcher (`masamong open`, the app icon) can reuse it instead of starting a second copy.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"masamong/internal/application"
	"masamong/internal/connectors/discord"
	"masamong/internal/fsutil"
	"masamong/internal/hostprofile"
	"masamong/internal/launcher"
	"masamong/internal/logfile"
	"masamong/internal/memlimit"
	"masamong/internal/observability"
	"masamong/internal/storage"
	"masamong/internal/transport/web"
)

// options are what the command line says.
type options struct {
	dataRoot, dbBackend, dsnRef, logFile, maintenance string
	forceWeb, supervise, yes                          bool
}

// readArgs reads the command line. done means that nothing is to start: a question was answered (code 0), or the
// line has a mistake (code 2). Everything that is no option is one, so `masamongd help` or `masamongd status` never
// starts the service, and no folder is made before the whole line was understood.
func readArgs(args []string, stdout, stderr io.Writer) (opt options, code int, done bool) {
	var version bool
	fs := flag.NewFlagSet("masamongd", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // what is wrong is said below, once
	fs.StringVar(&opt.dataRoot, "data-root", "", "instance data directory (default: the launcher's data folder)")
	fs.StringVar(&opt.dbBackend, "db-backend", "", "sqlite (the only backend; tidb is disabled, see storage.TiDBEnabled)")
	fs.StringVar(&opt.dsnRef, "dsn-ref", "", "TiDB DSN reference (unused while the TiDB backend is disabled)")
	fs.BoolVar(&opt.forceWeb, "web", false, "serve the admin console even if admin.web.enabled is false")
	fs.StringVar(&opt.logFile, "log-file", "", `log file, rotated at 10 MiB with 5 kept (default: <data-root>/logs/daemon.log; "-" = stderr only)`)
	fs.BoolVar(&opt.supervise, "supervise", false, "run the daemon as a child and start it again if it ends abnormally")
	fs.StringVar(&opt.maintenance, "maintenance", "", "offline maintenance: status, doctor, retry, rollback, cancel, abandon-update")
	fs.BoolVar(&opt.yes, "yes", false, "with --maintenance abandon-update: confirm without asking")
	fs.BoolVar(&version, "version", false, "print the version as JSON")
	if len(args) > 0 && (args[0] == "help" || args[0] == "version") {
		args = append([]string{"--" + args[0]}, args[1:]...)
	}
	err := fs.Parse(args)
	switch {
	case err != nil:
	case fs.NArg() > 0:
		err = fmt.Errorf("%q is not an option. To start, stop or check the service, use `masamong start`, `masamong stop` or `masamong status`", fs.Arg(0))
	case strings.HasPrefix(opt.dataRoot, "-"): // --data-root --web
		err = fmt.Errorf("--data-root needs a folder, not %s", opt.dataRoot)
	}
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, "masamongd runs the Masamong service. `masamong start` and `masamong stop` start and stop it.\n\nOptions:\n")
		fs.SetOutput(stdout)
		fs.PrintDefaults()
		return opt, 0, true
	case err != nil:
		fmt.Fprintf(stderr, "masamongd: %v\n  all options: masamongd --help\n", err)
		return opt, 2, true
	case version:
		_ = json.NewEncoder(stdout).Encode(map[string]any{"output": map[string]string{"version": application.Version}})
		return opt, 0, true
	}
	return opt, 0, false
}

func main() {
	opt, code, done := readArgs(os.Args[1:], os.Stdout, os.Stderr)
	if done {
		os.Exit(code)
	}
	dataRoot := opt.dataRoot
	if dataRoot == "" {
		dataRoot = launcher.DefaultDataRoot()
	}
	if err := fsutil.PrivateDir(dataRoot); err != nil {
		fmt.Fprintf(os.Stderr, "masamongd: protect data folder %s: %v\n", dataRoot, err)
		os.Exit(1)
	}
	if opt.maintenance != "" {
		maintenanceCLI(dataRoot, opt.maintenance, opt.yes)
		return
	}
	if opt.supervise {
		var args []string
		for _, a := range os.Args[1:] {
			if a != "--supervise" && a != "-supervise" && a != "--supervise=true" && a != "-supervise=true" {
				args = append(args, a)
			}
		}
		os.Exit(runSupervisor(dataRoot, args))
	}
	supervisor, _ := strconv.Atoi(os.Getenv(supervisedEnv))
	supervised := supervisor > 0
	_ = os.Unsetenv(supervisedEnv)
	log, closeLog := openLog(dataRoot, opt.logFile)
	defer closeLog()
	memlimit.ApplyAutomatic(log)
	// WHY before the store opens: the read pool and the page cache are chosen
	// once, from the profile installed here. Current stays at the medium limits
	// until Apply, which is what tests and library users keep.
	profile := hostprofile.Detect()
	hostprofile.Apply(profile)
	memoryMiB := "unknown"
	if profile.MemoryBytes > 0 {
		memoryMiB = strconv.FormatUint(profile.MemoryBytes>>20, 10)
	}
	log.Info("host profile", "tier", profile.Tier, "cpus", profile.CPUs, "memory_mib", memoryMiB, "source", profile.Source)
	restartBind := os.Getenv("_MASAMONG_RESTART_BIND")
	_ = os.Unsetenv("_MASAMONG_RESTART_BIND")
	if opt.dbBackend != "" || opt.dsnRef != "" {
		st, err := storage.LoadSettings(dataRoot)
		if err != nil {
			log.Error("storage.yaml", "err", err)
			os.Exit(1)
		}
		if opt.dbBackend != "" {
			st.Backend = opt.dbBackend
		}
		if opt.dsnRef != "" {
			st.DSNRef = opt.dsnRef
		}
		if err := storage.SaveSettings(dataRoot, st); err != nil {
			log.Error("storage.yaml", "err", err)
			os.Exit(1)
		}
	}
	lock, err := takeDataRoot(dataRoot)
	if err != nil {
		log.Error("lock", "err", err)
		os.Exit(launcher.ExitLocked)
	}
	restart, bind, err := run(dataRoot, opt.forceWeb, restartBind, supervisor, log)
	lock.Release()
	if err != nil {
		os.Exit(exitFor(err)) // run logged why; its deferred shutdown has already stopped the work and closed the database
	}
	if restart && supervised {
		os.Exit(launcher.ExitRestart) // the supervisor starts a fresh copy on the same address
	}
	if restart {
		self, err := os.Executable()
		if err == nil {
			log.Info("restarting")
			if bind != "" {
				err = os.Setenv("_MASAMONG_RESTART_BIND", bind)
			}
		}
		if err == nil {
			err = reexec(self)
		}
		if err == nil {
			return
		}
		log.Error("restart failed; start masamong again", "err", err)
		os.Exit(1)
	}
}

// exitFailed is the exit code of a daemon that logged why it could not go on.
const exitFailed = 1

// exitFor is the exit code of a run that failed.
func exitFor(err error) int {
	if storage.IsDamaged(err) {
		return launcher.ExitDamaged
	}
	return exitFailed
}

// takeDataRoot takes the data folder's daemon lock. A daemon.json left by the previous owner names a
// port that another program may hold by now, so it goes while this daemon holds the lock; the console
// writes a fresh record once it listens. Until then clients find no record to send the token to.
func takeDataRoot(dataRoot string) (*launcher.Lock, error) {
	lock, err := launcher.AcquireLock(dataRoot)
	if err != nil {
		return nil, err
	}
	launcher.RemoveInfo(dataRoot)
	return lock, nil
}

// openLog writes JSON lines to a rotating file so months of uptime cannot fill the disk. The lines also go
// to stderr when that is a terminal, a pipe or the systemd journal; a launcher that redirects stderr to a
// plain file gets only crashes there, not a second unbounded copy of the log. Records at Error or above
// are also kept in errors.log next to it, a small file that stays readable after a busy week.
//
// The logger is installed as the slog default too, so code that logs through slog.Default() reaches the
// same files. Every record passes through redaction, and carries the turn or job id of its context.
func openLog(dataRoot, path string) (*slog.Logger, func()) {
	if env := os.Getenv("MASAMONG_LOG_LEVEL"); env != "" {
		_ = observability.SetLevel(env) // a bad value is reported once the configuration is read
	}
	build := func(w io.Writer, errs io.Writer) *slog.Logger {
		var h slog.Handler = slog.NewJSONHandler(w, &slog.HandlerOptions{Level: observability.Level})
		if errs != nil {
			h = observability.Fanout(h, observability.MinLevel(slog.NewJSONHandler(errs, nil), slog.LevelError))
		}
		l := slog.New(observability.ContextHandler(observability.RedactHandler(h)))
		slog.SetDefault(l)
		return l
	}
	if path == "-" {
		return build(os.Stderr, nil), func() {}
	}
	if path == "" {
		path = filepath.Join(dataRoot, "logs", "daemon.log")
	}
	f, err := logfile.Open(path, 10<<20, 5)
	if err != nil {
		l := build(os.Stderr, nil)
		l.Warn("log file unavailable; logging to stderr only", "path", path, "err", err)
		return l, func() {}
	}
	var w io.Writer = f
	if st, err := os.Stderr.Stat(); err == nil && !st.Mode().IsRegular() {
		w = io.MultiWriter(f, os.Stderr)
	}
	closeLog := func() { _ = f.Close() }
	ef, err := logfile.Open(filepath.Join(filepath.Dir(path), "errors.log"), 5<<20, 3)
	if err != nil {
		l := build(w, nil)
		l.Warn("error log file unavailable; errors go to the main log only", "err", err)
		return l, closeLog
	}
	return build(w, ef), func() { _ = ef.Close(); closeLog() }
}

// Shutdown budget of the daemon itself. The supervisor derives its kill grace from these
// (childStopGrace) so the two cannot drift.
const (
	shutdownLifecycleDelay = 300 * time.Millisecond // console answers before the listener closes
	shutdownJobWait        = 15 * time.Second       // running jobs stop and record why before the database closes
	shutdownReplyWait      = 18 * time.Second       // in-flight replies record their outcome (gateway 12s + 3s)
)

// run serves until a signal or an operator stop (false) or an operator restart request (true). A
// failure is returned, not exited on, so the deferred shutdown still runs: jobs record why they
// stopped and the database closes. The caller decides the exit code.
func run(dataRoot string, forceWeb bool, restartBind string, supervisor int, log *slog.Logger) (restart bool, bind string, err error) {
	// a reset staged by instance.reset, or a restore staged by backup.restore, runs before the database
	// opens; the programs an in-app update replaced are cleaned up
	if err := application.CleanUpdateLeftovers(); err != nil {
		restart, bind = runMaintenance(dataRoot, restartBind, err, log)
		return restart, bind, nil
	}
	if err := application.RecoverMaintenance(dataRoot, log); err != nil {
		restart, bind = runMaintenance(dataRoot, restartBind, err, log)
		return restart, bind, nil
	}
	// the logger goes in with Open: the workers Open starts read svc.Log, so it is not swapped afterwards.
	// The backup of a new version's first start is not made here: on a large database it would keep everything
	// below waiting for minutes, and a stop request in that time would kill the process halfway. The scheduler
	// makes it beside the running service.
	svc, err := application.OpenLogged(dataRoot, nil, web.Embedded(), log)
	if storage.IsDamaged(err) {
		log.Error("the database is damaged and cannot be opened; put a backup in its place", "err", err, "command", launcher.CommandFor(dataRoot, "backup list"))
		return false, "", err
	}
	if err != nil {
		log.Error("open", "err", err)
		return false, "", err
	}
	defer svc.Close()
	log = svc.Log
	if !svc.Ready() {
		log.Warn("instance not initialised; finish setup in the console")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := web.New(svc)
	srv.Force = forceWeb
	srv.UseRestartBind(restartBind)
	life := watchLifecycle(ctx, cancel, svc.LifecycleRequests(), srv.PreserveSessionsForRestart, log)
	defer func() {
		if err == nil { // a failed run is not a clean stop: the next start counts it as one that ended abnormally
			svc.NoteStop(restart)
		}
	}()

	svc.ResumeJobs(ctx)
	defer svc.WaitJobs(shutdownJobWait) // before svc.Close: running jobs stop and record why
	go svc.RunMemoryWorker(ctx)
	go svc.RunScheduler(ctx)
	if svc.Doc().Discord.Enabled {
		// A missing token is not fatal: the console and CLI keep working and the dashboard shows the reason.
		gw, err := discord.Start(ctx, svc, svc.Doc().Discord, log)
		switch {
		case errors.Is(err, discord.ErrNoToken):
			log.Warn("discord enabled but no token present", "token_ref", svc.Doc().Discord.TokenRef)
		case err != nil:
			log.Error("discord gateway", "err", err)
		default:
			// replies in progress stop with the run context; let them record their outcome before the
			// database closes
			defer func() {
				if !gw.Wait(shutdownReplyWait) { // the gateway gives replies 12s + 3s (LIVE-20)
					log.Warn("discord: replies still running at shutdown")
				}
			}()
		}
	}
	if web.Embedded() {
		// written once the console listens, with the address it really got; without one when it is turned off, so
		// that nobody takes this service for one that is still starting
		srv.OnListen = func(addr string) {
			_ = launcher.WriteInfo(dataRoot, launcher.DaemonInfo{PID: os.Getpid(), Supervisor: supervisor, Bind: addr,
				Started: time.Now().UTC().Format(time.RFC3339), Version: application.Version, PortTaken: srv.PortTaken()})
		}
		defer launcher.RemoveInfo(dataRoot)
	}
	if err = srv.Listen(ctx); errors.Is(err, context.Canceled) {
		err = nil
	}
	if err != nil {
		log.Error("listen", "err", err)
	}
	// a console that failed to listen stops the run as a signal does, so the deferred waits below are not
	// left waiting on work that was never told to stop
	cancel()
	return life.result(), srv.Bind(), err
}

// lifecycleWatch turns an operator's stop or restart request into the end of the run.
type lifecycleWatch struct {
	done    chan struct{}
	restart bool // written by the watch before done closes
}

// watchLifecycle cancels the run when the console asks to stop or restart. A restart keeps the console
// sessions; the console gets shutdownLifecycleDelay to answer before the listener closes.
func watchLifecycle(ctx context.Context, cancel context.CancelFunc, requests <-chan application.Lifecycle, keepSessions func(), log *slog.Logger) *lifecycleWatch {
	w := &lifecycleWatch{done: make(chan struct{})}
	go func() {
		defer close(w.done)
		select {
		case l := <-requests:
			w.restart = l == application.Lifecycle("restart")
			if w.restart {
				keepSessions()
			}
			log.Info("lifecycle request", "request", string(l))
			// let the console answer the request before the listener closes
			time.Sleep(shutdownLifecycleDelay)
			cancel()
		case <-ctx.Done():
		}
	}()
	return w
}

// result reports whether the run ends in a restart. It waits for the watch to end, which it does once
// the run context is done: a signal and a request can arrive together, and the answer must be the one
// the watch acted on.
func (w *lifecycleWatch) result() bool {
	<-w.done
	return w.restart
}

// A failed maintenance operation never opens the SQL store. This small loopback
// recovery console remains reachable even when config or the database is broken.
func runMaintenance(root, bind string, problem error, log *slog.Logger) (bool, string) {
	log.Error("maintenance mode: bot and schedulers are off", "err", problem)
	bind = maintenanceConsoleBind(root, bind)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", bind)
	if err != nil {
		listener, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		log.Error("maintenance console unavailable", "err", err)
		return false, ""
	}
	bind = listener.Addr().String()
	srv := &http.Server{Addr: bind, Handler: maintenanceHandler(root, stop), ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	_ = launcher.WriteInfo(root, launcher.DaemonInfo{PID: os.Getpid(), Bind: bind, Version: application.Version, Started: time.Now().UTC().Format(time.RFC3339)})
	defer launcher.RemoveInfo(root)
	log.Warn("maintenance console reachable; stop daemon before using offline recovery commands", "bind", bind)
	if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("maintenance console", "err", err)
	}
	return false, bind
}

func maintenanceCLI(root, command string, yes bool) {
	if command == "status" || command == "doctor" {
		_ = json.NewEncoder(os.Stdout).Encode(application.MaintenanceStatus(root, "en"))
		return
	}
	lock, err := launcher.AcquireLock(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(launcher.ExitLocked)
	}
	defer lock.Release()
	switch command {
	case "retry":
		err = application.CleanUpdateLeftovers()
		if err == nil {
			err = application.RecoverMaintenance(root, slog.Default())
		}
	case "rollback":
		var handled bool
		handled, err = application.RollbackPendingUpdate()
		if err == nil && !handled {
			err = application.RollbackMaintenance(root)
		}
	case "cancel":
		err = application.CancelMaintenance(root)
	case "abandon-update":
		err = abandonUpdate(yes)
	default:
		err = fmt.Errorf("unknown maintenance command %q", command)
	}
	if err != nil {
		lock.Release()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stdout, "maintenance recovery complete; start masamongd again")
}
