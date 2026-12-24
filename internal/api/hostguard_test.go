package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func guardStatus(s *Server, method, host, remote, path string, hdr map[string]string) int {
	r := httptest.NewRequest(method, path, nil)
	r.Host, r.RemoteAddr = host, remote
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.guard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})).ServeHTTP(w, r)
	return w.Code
}

func TestHostGuardOpenMode(t *testing.T) {
	s := newHarness(t, "").api
	const local, lan = "127.0.0.1:50000", "192.168.0.9:50000"
	wipe := "/v1/disks/x/wipe"
	// DNS rebinding: Origin and Host agree on a foreign name, the peer is the local browser
	if c := guardStatus(s, "POST", "evil.example:8080", local, wipe, map[string]string{"Origin": "http://evil.example:8080"}); c != 403 {
		t.Fatalf("rebinding → %d", c)
	}
	for _, h := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080", "LOCALHOST"} {
		if c := guardStatus(s, "POST", h, local, wipe, nil); c != 200 {
			t.Fatalf("local %s → %d", h, c)
		}
	}
	// no token, no users: loopback only — even with a configured host or a forged Host header
	s.Hosts = []string{"nas.example"}
	for _, x := range [][2]string{{"192.168.0.2:8080", lan}, {"localhost:8080", lan}, {"nas.example", local}} {
		if c := guardStatus(s, "GET", x[0], x[1], "/v1/volumes", nil); c != 403 {
			t.Fatalf("open mode host=%s peer=%s → %d", x[0], x[1], c)
		}
	}
	// a token opens it to the network under allowed hosts only
	s.Token = "s3cret"
	hdr := map[string]string{"Authorization": "Bearer s3cret"}
	for h, want := range map[string]int{"192.168.0.2:8080": 200, "nas.example:8080": 200, "evil.example": 403, "nas.example.evil.example": 403} {
		if c := guardStatus(s, "GET", h, lan, "/v1/volumes", hdr); c != want {
			t.Fatalf("token mode %s → %d want %d", h, c, want)
		}
	}
}

// Tokens in URLs end up in proxy logs and browser history: only the Authorization header counts.
func TestQueryTokenRefused(t *testing.T) {
	s := newHarness(t, "s3cret").api
	const local = "127.0.0.1:50000"
	for _, path := range []string{"/v1/events/stream", "/v1/diagnostics", "/v1/jobs/j1/errors", "/v1/volumes", "/metrics"} {
		if c := guardStatus(s, "GET", "localhost", local, path+"?token=s3cret", nil); c != 403 {
			t.Fatalf("%s?token= → %d want 403", path, c)
		}
		if c := guardStatus(s, "GET", "localhost", local, path, map[string]string{"Authorization": "Bearer s3cret"}); c != 200 {
			t.Fatalf("%s with header → %d want 200", path, c)
		}
	}
}
