package main

import (
	"slices"
	"strings"
	"testing"
)

func TestAllowedOrigins(t *testing.T) {
	id := strings.Repeat("abcdefgh", 4)
	got, err := allowedOrigins(defaultOrigins, " "+id+" ,")
	if err != nil || !slices.Contains(got, "chrome-extension://"+id) || !slices.Contains(got, "tauri://localhost") {
		t.Fatalf("%v %v", got, err)
	}
	if got, _ := allowedOrigins(defaultOrigins, ""); slices.ContainsFunc(got, func(o string) bool { return strings.HasPrefix(o, "chrome-extension:") }) {
		t.Fatalf("no extension may be allowed by default: %v", got)
	}
	if _, err := allowedOrigins("chrome-extension://*", ""); err == nil {
		t.Fatal("wildcard accepted")
	}
	if _, err := allowedOrigins("", "*"); err == nil {
		t.Fatal("bad extension id accepted")
	}
}
