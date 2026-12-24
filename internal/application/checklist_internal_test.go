package application

import (
	"testing"

	"masamong/internal/launcher"
)

// The first five items are what the home page shows before "more": whether the bot is there tomorrow belongs to them.
// The item is left out where the system offers no such thing, and in practice mode.
func TestChecklistOffersToStartWithTheComputer(t *testing.T) {
	t.Parallel()
	st, asked := launcher.Autostart{Supported: true}, 0
	s := hookedService(t, func(h *serviceHooks) {
		h.autostart = func() launcher.Autostart { asked++; return st }
	})
	db, err := s.adminDB()
	if err != nil {
		t.Fatal(err)
	}
	item := func() (at int, done bool) {
		for i, c := range s.checklist(db, nil) {
			if c["id"] == "autostart" {
				return i, c["done"].(bool)
			}
		}
		return -1, false
	}
	if at, done := item(); at != 4 || done {
		t.Errorf("not registered yet: item %d, done %v", at, done)
	}
	st.Enabled = true
	if _, done := item(); done || asked != 1 {
		t.Errorf("the system was asked %d times within two minutes (done %v)", asked, done)
	}
	s.startup.drop() // what runtime.autostart.set does
	if at, done := item(); at != 4 || !done {
		t.Errorf("registered: item %d, done %v", at, done)
	}
	st.Linger = "off" // it starts when somebody logs in to the server, and stops at the logout
	s.startup.drop()
	if _, done := item(); done {
		t.Error("done although the bot stops when its user logs out")
	}
	st.Supported = false
	s.startup.drop()
	if at, _ := item(); at != -1 {
		t.Error("offered on a system that cannot do it")
	}
	st.Supported = true
	s.startup.drop()
	s.practice = true
	if at, _ := item(); at != -1 {
		t.Error("offered in practice mode")
	}
}
