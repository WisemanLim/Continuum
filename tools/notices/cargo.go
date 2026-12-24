package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const cargoManifest = "apps/desktop/src-tauri/Cargo.toml"

// rustTargets are the targets of the desktop job in release.yml (scripts/release-lint.py compares them).
var rustTargets = []struct{ platform, triple string }{
	{"Linux", "x86_64-unknown-linux-gnu"},
	{"macOS", "aarch64-apple-darwin"},
	{"macOS", "x86_64-apple-darwin"},
	{"Windows", "x86_64-pc-windows-msvc"},
}

func cargo(args ...string) ([]byte, error) {
	cmd := exec.Command("cargo", append(args, "--locked", "--manifest-path", cargoManifest)...)
	cmd.Stderr = os.Stderr
	b, err := cmd.Output()
	if err != nil {
		err = fmt.Errorf("cargo %s: %w", args[0], err)
	}
	return b, err
}

// rustCrates lists the crates linked into the desktop app: normal dependencies, without procedural macros
// and what only they use, because those run in the compiler.
func rustCrates() ([]component, error) {
	platforms, features := map[string][]string{}, map[string]string{} // by "name version"
	for _, t := range rustTargets {
		out, err := cargo("tree", "--target", t.triple, "-e", "normal,no-proc-macro", "--prefix", "none", "--no-dedupe", "-f", "{p}|{f}")
		if err != nil {
			return nil, err
		}
		for _, l := range strings.Split(string(out), "\n") {
			pkg, feat, ok := strings.Cut(strings.TrimSpace(l), "|")
			if !ok {
				continue
			}
			f := strings.Fields(pkg) // name vX.Y.Z [(source)]
			id := f[0] + " " + strings.TrimPrefix(f[1], "v")
			if p := platforms[id]; len(p) == 0 || p[len(p)-1] != t.platform {
				platforms[id] = append(p, t.platform)
			}
			features[id] += "," + feat
		}
	}
	b, err := cargo("metadata", "--format-version", "1")
	if err != nil {
		return nil, err
	}
	var meta struct {
		Packages []struct {
			Name, Version, License, Repository, Source string
			Authors                                    []string
			ManifestPath                               string `json:"manifest_path"`
		}
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return nil, err
	}
	var crates []component
	for _, p := range meta.Packages {
		id := p.Name + " " + p.Version
		if platforms[id] == nil || p.Source == "" { // not linked, or the app itself
			continue
		}
		c := component{name: p.Name, version: p.Version, license: p.License, authors: p.Authors, where: strings.Join(platforms[id], ", "),
			source: fmt.Sprintf("https://static.crates.io/crates/%s/%s-%s.crate", p.Name, p.Name, p.Version)}
		dir := filepath.Dir(p.ManifestPath)
		own := false
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case "benches", "examples", "fuzz", "test", "tests":
					if path != dir {
						return filepath.SkipDir
					}
				case "vendor":
					// libdbus sources, built only with the "vendored" feature; otherwise the system library is used
					if p.Name == "libdbus-sys" && !strings.Contains(features[id], "vendored") {
						return filepath.SkipDir
					}
				}
				return nil
			}
			if !isLicenseFile(d.Name()) {
				return nil
			}
			own = own || filepath.Dir(path) == dir
			return c.addFile(path)
		})
		if err != nil {
			return nil, err
		}
		if !own {
			var vcs struct{ Git struct{ Sha1 string } }
			if b, err := os.ReadFile(filepath.Join(dir, ".cargo_vcs_info.json")); err == nil {
				_ = json.Unmarshal(b, &vcs) // an unknown commit is reported by fromUpstream
			}
			if err := c.fromUpstream(p.Repository, vcs.Git.Sha1); err != nil {
				return nil, err
			}
		}
		if err := c.addExtras(); err != nil {
			return nil, err
		}
		crates = append(crates, c)
	}
	sortComponents(crates)
	return crates, nil
}
