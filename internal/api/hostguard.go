package api

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// hostOnly strips the port, brackets and trailing dot of a Host header.
func hostOnly(hostport string) string {
	h := hostport
	if u, err := url.Parse("//" + hostport); err == nil {
		h = u.Hostname()
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

func isLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// hostAllowed blocks DNS rebinding: a page on evil.example re-pointed at this Controller still sends
// "Host: evil.example". Loopback names, IP literals (rebinding needs a DNS name), this machine's own name
// and CONTINUUM_ALLOWED_HOSTS are accepted.
func (s *Server) hostAllowed(hostport string) bool {
	h := hostOnly(hostport)
	if isLoopback(h) || net.ParseIP(h) != nil {
		return true
	}
	if own, err := os.Hostname(); err == nil && own != "" {
		own = strings.ToLower(own)
		if h == own || h == own+".local" {
			return true
		}
	}
	for _, a := range s.Hosts {
		if a = strings.TrimSpace(a); a != "" && h == hostOnly(a) {
			return true
		}
	}
	return false
}

// localRequest reports whether the request was made on this machine to a loopback address and was not relayed
// by a reverse proxy.
func localRequest(r *http.Request) bool {
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-Ip", "Via"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && isLoopback(peer) && isLoopback(hostOnly(r.Host))
}

func (s *Server) tokenMatches(tok string) bool {
	return s.Token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.Token)) == 1
}
