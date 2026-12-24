package launcher

import "testing"

func TestTheRegistryProgramOpensNoWindow(t *testing.T) {
	cmd := reg("query", `HKCU\Software\Microsoft\Windows\CurrentVersion`)
	if a := cmd.SysProcAttr; a == nil || !a.HideWindow || a.CreationFlags&createNoWindow == 0 {
		t.Fatalf("reg would open a console window: %+v", a)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reg does not answer without a window: %v\n%s", err, out)
	}
}
