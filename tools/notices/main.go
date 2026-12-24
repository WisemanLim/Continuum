// Command notices writes THIRD_PARTY_NOTICES.md: the licenses of everything compiled or bundled into the released
// artifacts (FR-R07, FR-S08) - Go modules, Rust crates of the desktop app, npm packages of the web UI and extension.
// The lists come from go.mod, Cargo.lock and pnpm-lock.yaml for every released platform, so the output does not
// depend on the host OS. It needs go, cargo and an installed node_modules; the module and crate caches are filled
// if something is missing.
//
//	pnpm install --frozen-lockfile && go run ./tools/notices -o THIRD_PARTY_NOTICES.md
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// targets are the released platforms: goos × goarch in .goreleaser.yaml (scripts/release-lint.py compares them).
var targets = []string{
	"darwin/amd64", "darwin/arm64",
	"linux/amd64", "linux/arm64",
	"windows/amd64", "windows/arm64",
}

type module struct {
	Path, Version, Dir string
	Main               bool
	Replace            *module
}

// component is one third-party package in the notices.
type component struct {
	name, version, license string
	where                  string // platforms or bundles
	source                 string // where the unmodified source is, for licenses that ask for it
	authors, notes, texts  []string
}

var (
	licenseFiles = regexp.MustCompile(`(?i)^((un)?licen[cs]e|copying|copyright(notice)?|notice|patents|authors|third.?party)([^a-z].*)?$`)
	notText      = regexp.MustCompile(`(?i)\.(go|rs|py|js|ts|toml|json|html)$`)
	copyleft     = regexp.MustCompile(`GPL|MPL|EPL|CDDL|EUPL|OSL|CC-BY-SA|see text|not found`)
)

func isLicenseFile(name string) bool {
	return licenseFiles.MatchString(name) && !notText.MatchString(name)
}

// notLinked are license files next to linked code that cover something else.
var notLinked = []string{
	"crypto/internal/boring/LICENSE", // BoringCrypto object files, only with GOEXPERIMENT=boringcrypto
	"/LICENSE-LOGO",                  // modernc.org/memory: the picture in its README
}

// clean makes the text independent of the checkout and keeps it valid UTF-8 (old files are Latin-1).
func clean(b []byte) string {
	if !utf8.Valid(b) {
		r := make([]rune, len(b))
		for i, c := range b {
			r[i] = rune(c)
		}
		b = []byte(string(r))
	}
	lines := strings.Split(strings.TrimPrefix(string(b), "\ufeff"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r\f")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

func (c *component) addFile(path string) error {
	b, err := os.ReadFile(path)
	if err == nil {
		c.texts = append(c.texts, clean(b))
	}
	return err
}

// addDir adds the license files directly in dir.
func (c *component) addDir(dir string) error {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		skip := slices.ContainsFunc(notLinked, func(s string) bool { return strings.HasSuffix(filepath.ToSlash(p), s) })
		if e.IsDir() || skip || !isLicenseFile(e.Name()) {
			continue
		}
		if err := c.addFile(p); err != nil {
			return err
		}
	}
	return nil
}

// addPackages adds the license files of root and of every directory between it and the linked packages.
func (c *component) addPackages(root string, packages map[string]bool) error {
	dirs := map[string]bool{root: true}
	for d := range packages {
		for ; len(d) > len(root) && !dirs[d]; d = filepath.Dir(d) {
			dirs[d] = true
		}
	}
	sorted := make([]string, 0, len(dirs))
	for d := range dirs {
		sorted = append(sorted, d)
	}
	sort.Strings(sorted)
	for _, d := range sorted {
		if err := c.addDir(d); err != nil {
			return err
		}
	}
	return nil
}

func sortComponents(c []component) {
	sort.Slice(c, func(i, j int) bool {
		if c[i].name != c[j].name {
			return c[i].name < c[j].name
		}
		return c[i].version < c[j].version
	})
}

// classify names the licenses in a text (good enough for a notice index; the full text is included).
func classify(text string) []string {
	t := strings.ToLower(text)
	has := func(s string) bool { return strings.Contains(t, s) }
	var ids []string
	if has("apache license") && has("version 2.0") {
		ids = append(ids, "Apache-2.0")
	}
	if has("mozilla public license") && has("2.0") {
		return append(ids, "MPL-2.0") // its text names the GPL family
	}
	if has("permission is hereby granted, free of charge") {
		ids = append(ids, "MIT")
	}
	if has("permission to use, copy, modify, and/or distribute") {
		ids = append(ids, "ISC")
	}
	if has("redistribution and use in source and binary forms") {
		if has("neither the name") || has("endorse or promote") {
			ids = append(ids, "BSD-3-Clause")
		} else {
			ids = append(ids, "BSD-2-Clause")
		}
	}
	if has("cc0 1.0") || has("creative commons legal code") {
		ids = append(ids, "CC0-1.0")
	}
	if has("gnu lesser general public license") {
		ids = append(ids, "LGPL")
	} else if has("gnu general public license") {
		ids = append(ids, "GPL")
	}
	return ids
}

// listDeps prints "module path|directory" of every package linked into the binaries for one target (not test-only
// dependencies), with the release build settings: no cgo, no build tags. The path is empty for the standard library.
func listDeps(goos, goarch string) ([]byte, error) {
	cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{.Path}}{{end}}|{{.Dir}}", "./cmd/...")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=", "GOOS="+goos, "GOARCH="+goarch)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

// linkedModules merges what list reports for each target: module path -> package directories.
func linkedModules(targets []string, list func(goos, goarch string) ([]byte, error)) (map[string]map[string]bool, error) {
	used := map[string]map[string]bool{}
	for _, t := range targets {
		goos, goarch, _ := strings.Cut(t, "/")
		b, err := list(goos, goarch)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t, err)
		}
		for _, l := range strings.Split(string(b), "\n") {
			mod, dir, ok := strings.Cut(strings.TrimSpace(l), "|")
			if !ok || dir == "" {
				continue
			}
			if used[mod] == nil {
				used[mod] = map[string]bool{}
			}
			used[mod][dir] = true
		}
	}
	return used, nil
}

// goModules lists the linked modules and, first, the standard library of the Go that builds.
func goModules() ([]component, error) {
	used, err := linkedModules(targets, listDeps)
	if err != nil {
		return nil, fmt.Errorf("go list -deps: %w", err)
	}
	env, err := exec.Command("go", "env", "GOROOT", "GOVERSION").Output()
	if err != nil {
		return nil, fmt.Errorf("go env: %w", err)
	}
	root, version, _ := strings.Cut(strings.TrimSpace(string(env)), "\n")
	root = strings.TrimSpace(root)
	std := component{name: "Go standard library and runtime", version: strings.TrimPrefix(strings.TrimSpace(version), "go"),
		notes: []string{"some source files of the runtime also carry notices of their own (Plan 9/Inferno, FreeBSD msun, Cephes); see https://go.dev/src"}}
	if err := std.addPackages(filepath.Clean(root), used[""]); err != nil {
		return nil, err
	}
	mb, err := exec.Command("go", "list", "-m", "-json", "all").Output()
	if err != nil {
		return nil, fmt.Errorf("go list -m: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(mb))
	var mods []component
	for {
		var m module
		if err := dec.Decode(&m); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		if m.Main || used[m.Path] == nil {
			continue
		}
		if m.Replace != nil {
			m.Dir = m.Replace.Dir
		}
		c := component{name: m.Path, version: m.Version, source: "https://proxy.golang.org/" + m.Path + "/@v/" + m.Version + ".zip"}
		if err := c.addPackages(m.Dir, used[m.Path]); err != nil {
			return nil, err
		}
		mods = append(mods, c)
	}
	sortComponents(mods)
	mods = append([]component{std}, mods...)
	for i := range mods { // Go modules declare no license: name it from the texts, without lists of other projects' licenses
		var ids []string
		for _, t := range mods[i].texts {
			if len(t) > 0 && !strings.HasPrefix(t, "# Third-Party") {
				ids = append(ids, classify(t)...)
			}
		}
		slices.Sort(ids)
		mods[i].license = strings.Join(slices.Compact(ids), ", ")
		if mods[i].license == "" {
			mods[i].license = "see text"
		}
	}
	return mods, nil
}

func fail(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func main() {
	out := flag.String("o", "", "output file (default stdout)")
	flag.Parse()
	mods, err := goModules()
	fail(err)
	crates, err := rustCrates()
	fail(err)
	extra, err := prebuiltComponents()
	fail(err)
	pkgs, err := npmPackages()
	fail(err)

	w, missing := render([]section{
		{"Go modules", "Linked into `continuum`, `continuum-controller` and `continuum-agent` (archives, deb/rpm packages, container\n" +
			"images; the desktop app contains the controller) on any released platform. The licenses are named from the texts.", "", mods},
		{"Rust crates", "Linked into the desktop app, after two components that are already compiled. Procedural macros and build\n" +
			"scripts are not part of it. Where a crate offers a choice (`OR`, `/`), the texts it ships are reproduced.", "Platforms", append(extra, crates...)},
		{"npm packages", "Bundled into the web UI (controller image, desktop app) and the browser extension: the production dependencies,\n" +
			"and the build tools that add runtime code to the output. No fonts or icon sets are bundled.", "Bundled in", pkgs},
	})
	if *out == "" {
		os.Stdout.Write(w)
	} else {
		fail(os.WriteFile(*out, w, 0o644))
	}
	fmt.Fprintf(os.Stderr, "notices: %d Go modules, %d Rust crates, %d npm packages, %d without a license file\n",
		len(mods)-1, len(crates), len(pkgs), missing)
	if missing > 0 {
		os.Exit(2) // a release must not ship a dependency whose license is unknown
	}
}
