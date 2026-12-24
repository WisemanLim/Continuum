package api

import (
	"context"
	"encoding/json"
	"testing"

	"continuum/internal/auth"
	"continuum/internal/core"
	"continuum/internal/store"
	"continuum/internal/store/storetest"
	"continuum/internal/transfer"
)

// The first administrator can be created from another machine with the setup token, which then stops working.
func TestSetupToken(t *testing.T) {
	db, err := store.Open(storetest.URL(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	c, err := core.Open(context.Background(), db, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := transfer.New(c)
	t.Cleanup(func() { e.Shutdown(); db.Close() })
	a := auth.New(c)
	a.Iterations = 1000
	s := (&Server{C: c, E: e, Auth: a, SetupToken: "setup-123", Hosts: []string{"controller.lan"}}).Handler()
	do := func(method, path, tok, body string) (int, map[string]any) {
		hdr := map[string]string{}
		if tok != "" {
			hdr["Authorization"] = "Bearer " + tok
		}
		w := raw(s, method, path, "192.0.2.7:5000", "controller.lan:8080", hdr, body)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if st, out := do("GET", "/v1/auth/status", "", ""); st != 200 || out["setup_required"] != true {
		t.Fatalf("status: %d %v", st, out["setup_required"])
	}
	if st, _ := do("POST", "/v1/users", "wrong", firstAdmin); st != 401 {
		t.Fatalf("wrong token: %d", st)
	}
	if st, _ := do("POST", "/v1/users", "setup-123", firstAdmin); st != 201 {
		t.Fatalf("setup: %d", st)
	}
	if st, _ := do("GET", "/v1/users", "setup-123", ""); st != 401 {
		t.Fatalf("setup token after setup: %d", st)
	}
	if _, out := do("GET", "/v1/auth/status", "", ""); out["setup_required"] != false || out["enabled"] != true {
		t.Fatalf("status after setup: %v", out)
	}
}
