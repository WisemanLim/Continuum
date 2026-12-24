package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"continuum/internal/auth"
	"continuum/internal/transfer"
)

// raw sends a request that claims the given peer address and Host.
func raw(h http.Handler, method, path, peer, host string, hdr map[string]string, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr, r.Host = peer, host
	r.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const firstAdmin = `{"username":"admin","password":"0123456789","role":"system-admin"}`

// Before the first account exists only this machine is trusted, not every network peer.
func TestNoAccountIsNotOpenToTheNetwork(t *testing.T) {
	s := newHarness(t, "").srv.Config.Handler
	for name, c := range map[string]struct {
		peer, host string
		hdr        map[string]string
	}{
		"lan peer":      {"192.0.2.7:5000", "controller.lan:8080", nil},
		"lan peer, lie": {"192.0.2.7:5000", "localhost:8080", nil},
		"local proxy":   {"127.0.0.1:5000", "localhost:8080", map[string]string{"X-Forwarded-For": "192.0.2.7"}},
	} {
		for _, q := range []struct{ method, path, body string }{{"GET", "/v1/fs/browse", ""}, {"GET", "/metrics", ""}, {"POST", "/v1/users", firstAdmin}} {
			if w := raw(s, q.method, q.path, c.peer, c.host, c.hdr, q.body); w.Code != 401 {
				t.Errorf("%s: %s %s → %d", name, q.method, q.path, w.Code)
			}
		}
	}
	for _, host := range []string{"localhost:8080", "127.0.0.1:8080", "[::1]:8080"} {
		if w := raw(s, "GET", "/v1/info", "127.0.0.1:5000", host, nil, ""); w.Code != 200 {
			t.Errorf("this machine as %s → %d", host, w.Code)
		}
	}
}

// A page whose own domain resolves to 127.0.0.1 is same-origin to itself, but it is not this machine's UI.
func TestReboundDomainIsRefused(t *testing.T) {
	s := newHarness(t, "").srv.Config.Handler
	o := map[string]string{"Origin": "http://evil.example:8080"}
	for _, q := range []struct{ method, path, body string }{{"GET", "/v1/fs/browse", ""}, {"POST", "/v1/users", firstAdmin}} {
		if w := raw(s, q.method, q.path, "127.0.0.1:5000", "evil.example:8080", o, q.body); w.Code != 401 {
			t.Errorf("%s %s → %d", q.method, q.path, w.Code)
		}
	}
}

// FR-S01: an operator cannot use COPY or the folder picker to read arbitrary files of the Controller host.
func TestOperatorCannotCopyServerFiles(t *testing.T) {
	h, login := authHarness(t)
	h.tok = tokenOf(login("admin", "0123456789", ""))
	h.do("POST", "/v1/users", map[string]string{"username": "op1", "password": "pass-op1-1234", "role": "operator"}, nil)
	p := filepath.Join(h.root, "disk")
	os.MkdirAll(p, 0o755)
	var res struct {
		Disk struct {
			ID string `json:"disk_id"`
		}
	}
	h.do("POST", "/v1/disks", map[string]any{"path": p, "min_free_bytes": 0}, &res)
	if st := h.do("POST", "/v1/volumes", map[string]any{"name": "pool", "min_free_bytes": 0, "disk_ids": []string{res.Disk.ID}}, nil); st != 201 {
		t.Fatalf("volume: %d", st)
	}
	src := filepath.Join(h.root, "server-only.txt")
	os.WriteFile(src, []byte("x"), 0o600)
	h.tok = tokenOf(login("op1", "pass-op1-1234", ""))
	for _, path := range []string{"/v1/plan", "/v1/jobs"} {
		if st := h.do("POST", path, transfer.PlanRequest{Volume: "pool", Source: src, Destination: "/x"}, nil); st != 403 {
			t.Errorf("%s: %d", path, st)
		}
	}
	if st := h.do("GET", "/v1/fs/browse?path="+url.QueryEscape(h.root), nil, nil); st != 403 {
		t.Errorf("browse: %d", st)
	}
}

// ssoLogin runs the whole redirect flow against the fake IdP; it returns the status and the session token.
func ssoLogin(t *testing.T, h *harness, idp *fakeIdP) (int, string) {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Get(h.srv.URL + "/v1/auth/oidc/login?return=/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	loc, _ := url.Parse(res.Header.Get("Location"))
	idp.challenge, idp.nonce = loc.Query().Get("code_challenge"), loc.Query().Get("nonce")
	res, err = c.Get(h.srv.URL + "/v1/auth/oidc/callback?code=good-code&state=" + url.QueryEscape(loc.Query().Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	_, tok, _ := strings.Cut(res.Header.Get("Location"), "#oidc_token=")
	return res.StatusCode, tok
}

func enableSSO(h *harness, idp *fakeIdP) {
	h.do("PUT", "/v1/settings", map[string]string{"oidc.issuer": idp.srv.URL, "oidc.client_id": "continuum", "oidc.client_secret": "placeholder-secret",
		"oidc.redirect_url": h.srv.URL + "/v1/auth/oidc/callback", "oidc.default_role": "operator"}, nil)
}

// FR-S02: an SSO identity is not somebody's account just because the names match.
func TestSSODoesNotTakeOverByName(t *testing.T) {
	h, login := authHarness(t)
	h.tok = tokenOf(login("admin", "0123456789", ""))
	idp := newFakeIdP(t) // says preferred_username=alice
	enableSSO(h, idp)
	if st := h.do("POST", "/v1/users", map[string]string{"username": "alice", "password": "0123456789", "role": "system-admin"}, nil); st != 201 {
		t.Fatalf("create: %d", st)
	}
	if st, tok := ssoLogin(t, h, idp); st != 403 || tok != "" {
		t.Fatalf("SSO signed in to the local account: %d", st)
	}
	// an administrator allows the link; it then belongs to that subject only
	if st := h.do("PATCH", "/v1/users/alice", map[string]any{"link_sso": true}, nil); st != 200 {
		t.Fatalf("link: %d", st)
	}
	for i := 0; i < 2; i++ {
		if st, tok := ssoLogin(t, h, idp); st != 302 || tok == "" {
			t.Fatalf("linked login %d: %d", i, st)
		}
	}
	idp.sub = "someone-else"
	if st, _ := ssoLogin(t, h, idp); st != 403 {
		t.Fatalf("another subject with the same name: %d", st)
	}
	idp.sub = "alice@example.test"
	h.do("PATCH", "/v1/users/alice", map[string]any{"link_sso": false}, nil)
	if st, _ := ssoLogin(t, h, idp); st != 403 {
		t.Fatalf("after unlinking: %d", st)
	}
}

// FR-S01: account administration never yields more power than the administrator has.
func TestNoSelfPromotion(t *testing.T) {
	h, login := authHarness(t)
	h.tok = tokenOf(login("admin", "0123456789", ""))
	h.do("POST", "/v1/users", map[string]string{"username": "admin2", "password": "0123456789", "role": "system-admin"}, nil)
	h.do("POST", "/v1/users", map[string]string{"username": "sec1", "password": "pass-sec1-1234", "role": "security-admin"}, nil)
	h.do("POST", "/v1/users", map[string]string{"username": "view1", "password": "pass-view1-1234", "role": "viewer"}, nil)
	h.tok = tokenOf(login("sec1", "pass-sec1-1234", ""))
	for _, c := range []struct {
		what, method, path string
		body               any
	}{
		{"own role up", "PATCH", "/v1/users/sec1", map[string]string{"role": "system-admin"}},
		{"own role sideways", "PATCH", "/v1/users/sec1", map[string]string{"role": "storage-admin"}},
		{"someone else up", "PATCH", "/v1/users/view1", map[string]string{"role": "system-admin"}},
		{"new system admin", "POST", "/v1/users", map[string]string{"username": "mine", "password": "0123456789", "role": "system-admin"}},
		{"reset a system admin's password", "PATCH", "/v1/users/admin2", map[string]string{"password": "stolen-0123456"}},
		{"disable a system admin", "PATCH", "/v1/users/admin2", map[string]bool{"disabled": true}},
		{"demote a system admin", "PATCH", "/v1/users/admin2", map[string]string{"role": "viewer"}},
		{"delete a system admin", "DELETE", "/v1/users/admin2", nil},
	} {
		if st := h.do(c.method, c.path, c.body, nil); st != 403 {
			t.Errorf("%s: %d", c.what, st)
		}
	}
	if st := h.do("PATCH", "/v1/users/view1", map[string]string{"role": "operator"}, nil); st != 200 {
		t.Errorf("ordinary role change: %d", st)
	}
	if st := h.do("PUT", "/v1/auth/password", map[string]string{"old_password": "pass-sec1-1234", "new_password": "pass-sec1-5678"}, nil); st != 200 {
		t.Errorf("own password: %d", st)
	}
	h.tok = tokenOf(login("sec1", "pass-sec1-5678", ""))
	var us []auth.User
	h.do("GET", "/v1/users", nil, &us)
	for _, u := range us {
		if u.Username == "admin2" && (u.Role != "system-admin" || u.Disabled) || u.Username == "sec1" && u.Role != "security-admin" {
			t.Errorf("changed: %+v", u)
		}
	}
}
