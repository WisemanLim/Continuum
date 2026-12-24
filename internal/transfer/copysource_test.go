package transfer

import (
	"os"
	"path/filepath"
	"testing"

	"continuum/internal/core"
)

// FR-S01: who may copy what from the Controller host.
func TestCopySource(t *testing.T) {
	v := newEnv(t)
	d := v.disk("d1", 100*MiB)
	v.volume(0, d)
	home := filepath.Join(v.root, "home")
	put(t, filepath.Join(home, "import/ok.txt"), "ok")
	put(t, filepath.Join(home, "import2/no.txt"), "no")
	put(t, filepath.Join(home, "state/ca.key"), "secret")
	put(t, filepath.Join(home, "local.db"), "db")
	v.e.CopyRoots = []string{filepath.Join(home, "import")}
	v.e.Private = []string{filepath.Join(home, "state"), filepath.Join(home, "local.db")}
	try := func(src string, restricted bool) string {
		_, err := v.e.Plan(v.ctx, PlanRequest{Volume: "research-pool", Source: src, Destination: "/x", Restricted: restricted})
		return core.CodeOf(err)
	}
	for _, c := range []struct {
		src        string
		restricted bool
		want       string
	}{
		{"import/ok.txt", true, ""},
		{"import2/no.txt", true, core.CodePermission},
		{"import/../import2", true, core.CodePermission},
		{"import2/no.txt", false, ""},
		{"state/ca.key", false, core.CodePermission},
		{"local.db", false, core.CodePermission},
	} {
		if got := try(home+"/"+c.src, c.restricted); got != c.want {
			t.Errorf("%s restricted=%v: %q, want %q", c.src, c.restricted, got, c.want)
		}
	}
	// copying a parent folder leaves the private files out
	pr, err := v.e.Plan(v.ctx, PlanRequest{Volume: "research-pool", Source: home, Destination: "/x"})
	if err != nil || len(pr.items) != 2 {
		t.Fatalf("home: %v %+v", err, pr)
	}
	// a link inside an allowed folder does not widen it
	if os.Symlink(filepath.Join(home, "import2"), filepath.Join(home, "import", "link")) == nil {
		if got := try(filepath.Join(home, "import/link/no.txt"), true); got != core.CodePermission {
			t.Errorf("through a link: %q", got)
		}
	}
}
