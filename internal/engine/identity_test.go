package engine

import (
	"testing"

	"github.com/DevWizardHQ/snapback/internal/config"
)

func TestSetupIdentity(t *testing.T) {
	var a, b config.Config
	must(t, SetupIdentity(&a, "web-1"))
	must(t, SetupIdentity(&b, "web-1"))
	if a.Server.Name != "web-1" || len(a.Server.ID) != 6 || a.Server.ID == b.Server.ID {
		t.Errorf("got %+v and %+v", a.Server, b.Server)
	}
	if a.Server.MachineID == "" || a.Server.MachineID != b.Server.MachineID {
		t.Errorf("machine %q and %q", a.Server.MachineID, b.Server.MachineID)
	}
	if err := SetupIdentity(&a, "../x"); err == nil {
		t.Error("accepted a bad name")
	}
}

func TestIdentityChanged(t *testing.T) {
	x := newEnv(t)
	var c config.Config
	if x.IdentityChanged(c) {
		t.Error("an identity without a machine must not count as changed")
	}
	must(t, SetupIdentity(&c, "web"))
	if x.IdentityChanged(c) {
		t.Error("changed on the same machine")
	}
	c.Server.MachineID = "other"
	if !x.IdentityChanged(c) {
		t.Error("a clone was not noticed")
	}
}

func TestAdopt(t *testing.T) {
	var c config.Config
	must(t, Adopt(&c, "old-web-ffff00"))
	if c.Server.Name != "old-web" || c.Server.ID != "ffff00" || c.Server.MachineID == "" {
		t.Errorf("got %+v", c.Server)
	}
	for _, bad := range []string{"web", "-abc", "../x-abc", "web-"} {
		if err := Adopt(&c, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
