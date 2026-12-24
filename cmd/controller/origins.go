package main

import (
	"fmt"
	"regexp"
	"strings"
)

const defaultOrigins = "http://localhost:5173,http://127.0.0.1:5173,tauri://localhost,http://tauri.localhost,https://tauri.localhost"

var extensionID = regexp.MustCompile(`^[a-p]{32}$`) // Chromium extension ids

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// allowedOrigins merges CONTINUUM_ALLOWED_ORIGINS and the origins of CONTINUUM_EXTENSION_IDS. Wildcards are refused:
// chrome-extension://* would let every installed extension drive the API.
func allowedOrigins(origins, extensionIDs string) ([]string, error) {
	out := splitList(origins)
	for _, o := range out {
		if strings.Contains(o, "*") {
			return nil, fmt.Errorf("CONTINUUM_ALLOWED_ORIGINS: wildcard %q is not supported — list exact origins (browser extension: CONTINUUM_EXTENSION_IDS=<id>)", o)
		}
	}
	for _, id := range splitList(extensionIDs) {
		if !extensionID.MatchString(id) {
			return nil, fmt.Errorf("CONTINUUM_EXTENSION_IDS: %q is not an extension id (see chrome://extensions)", id)
		}
		out = append(out, "chrome-extension://"+id)
	}
	return out, nil
}
