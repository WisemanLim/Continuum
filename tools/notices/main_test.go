package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLinkedModulesMergesTargets(t *testing.T) {
	out := map[string]string{
		"darwin/arm64":  "|/go/src/os\nexample.com/common|/m/common\nexample.com/mac|/m/mac\nexample.com/common|/m/common/x\n",
		"windows/amd64": "example.com/common|/m/common\r\nexample.com/win|/m/win\r\n",
	}
	list := func(goos, goarch string) ([]byte, error) {
		s, ok := out[goos+"/"+goarch]
		if !ok {
			return nil, errors.New("unexpected target")
		}
		return []byte(s), nil
	}
	got, err := linkedModules([]string{"darwin/arm64", "windows/amd64"}, list)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]bool{
		"":                   {"/go/src/os": true},
		"example.com/common": {"/m/common": true, "/m/common/x": true},
		"example.com/mac":    {"/m/mac": true},
		"example.com/win":    {"/m/win": true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := linkedModules([]string{"darwin/arm64", "plan9/386"}, list); err == nil {
		t.Fatal("a failing target must fail the whole run")
	}
}

func TestIsLicenseFile(t *testing.T) {
	for _, n := range []string{"LICENSE", "LICENSE.txt", "LICENSE-3RD-PARTY.md", "LICENSE-GO", "license-mit", "LICENCE", "COPYING",
		"NOTICE", "PATENTS", "AUTHORS.md", "UNLICENSE", "LICENSE_APACHE-2.0", "CopyrightNotice.txt", "THIRD-PARTY-LICENSE", "THIRD_PARTY_NOTICES"} {
		if !isLicenseFile(n) {
			t.Errorf("%s must be taken", n)
		}
	}
	for _, n := range []string{"notice_response.go", "license.rs", "licenses.json", "README.md", "authorship.txt", "CONTRIBUTORS"} {
		if isLicenseFile(n) {
			t.Errorf("%s must not be taken", n)
		}
	}
}

// License files count from the module root down to the linked packages, not in other directories.
func TestAddPackagesNested(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"LICENSE": "root", "PATENTS": "patents\r\n", "a/LICENSE": "a", "a/b/COPYING": "b", "testdata/LICENSE": "unused", "a/LICENSE-LOGO": "logo",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var c component
	if err := c.addPackages(root, map[string]bool{filepath.Join(root, "a", "b"): true}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.texts, " "); got != "root patents a b" {
		t.Fatalf("got %q", got)
	}
}

func TestBundledPackages(t *testing.T) {
	var lock pnpmLock
	if err := yaml.Unmarshal([]byte(`
importers:
  apps/web:
    dependencies: { ui: { version: 1.0.0(react@2.0.0) } }
    devDependencies: { vite: { version: 8.0.0 }, vitest: { version: 5.0.0 } }
  apps/extension:
    dependencies: { react: { version: 2.0.0 } }
    devDependencies: { wxt: { version: 0.1.0(vite@8.0.0) } }
snapshots:
  ui@1.0.0(react@2.0.0): { dependencies: { react: 2.0.0, "@s/x": 1.1.0 } }
  react@2.0.0: {}
  "@s/x@1.1.0": {}
  vite@8.0.0: { dependencies: { rolldown: 1.0.0, postcss: 8.0.0 } }
  rolldown@1.0.0: {}
  wxt@0.1.0(vite@8.0.0): { dependencies: { vite: 8.0.0, "@wxt-dev/browser": 0.3.0 } }
  "@wxt-dev/browser@0.3.0": {}
`), &lock); err != nil {
		t.Fatal(err)
	}
	got, err := lock.bundled()
	if err != nil {
		t.Fatal(err)
	}
	web, ext := "web UI", "extension"
	want := map[string][]string{
		"ui@1.0.0": {web}, "@s/x@1.1.0": {web}, "react@2.0.0": {web, ext}, "vite@8.0.0": {web, ext}, "rolldown@1.0.0": {web, ext},
		"wxt@0.1.0": {ext}, "@wxt-dev/browser@0.3.0": {ext},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestRender(t *testing.T) {
	b, missing := render([]section{{"S", "intro", "", []component{
		{name: "a", version: "1", license: "MIT", texts: []string{"same  text"}},
		{name: "b", version: "2", license: "MPL-2.0", source: "https://example.com/b", texts: []string{"same text", "with\n```\nfence"}},
		{name: "c", version: "3", license: "MIT OR GPL-2.0"},
	}}})
	s := string(b)
	for _, want := range []string{"| a | 1 | MIT | [1] |", "| b | 2 | MPL-2.0 | [1] [2] |", "### [1]\n\na 1, b 2\n", "````text\nwith\n```\nfence\n````",
		"- b 2: MPL-2.0, unmodified; source code: <https://example.com/b>"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	if missing != 1 || strings.Contains(s, "- c 3") {
		t.Errorf("missing = %d\n%s", missing, s)
	}
}
