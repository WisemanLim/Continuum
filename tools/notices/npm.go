package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// npmBundles are the pnpm workspace projects whose build output is shipped. Bundled are their "dependencies" and,
// from the build tools (devDependencies), the packages that inject runtime code into the output: helpers and the
// modulepreload polyfill of Vite/Rolldown, and the entrypoint runtime of WXT. Each is a path from the project.
var npmBundles = []struct {
	name, importer string
	runtimes       [][]string
}{
	{"web UI", "apps/web", [][]string{{"vite"}, {"vite", "rolldown"}}},
	{"extension", "apps/extension", [][]string{{"wxt"}, {"wxt", "@wxt-dev/browser"}, {"wxt", "vite"}, {"wxt", "vite", "rolldown"}}},
}

type pnpmLock struct {
	Importers map[string]struct {
		Dependencies    map[string]struct{ Version string }
		DevDependencies map[string]struct{ Version string } `yaml:"devDependencies"`
	}
	Snapshots map[string]struct {
		Dependencies         map[string]string
		OptionalDependencies map[string]string `yaml:"optionalDependencies"`
	}
}

// bundled returns the bundles that contain each package (name@version).
func (l pnpmLock) bundled() (map[string][]string, error) {
	where := map[string][]string{}
	key := func(name, version string) (string, error) {
		for _, k := range []string{name + "@" + version, version} { // the latter for aliases
			if _, ok := l.Snapshots[k]; ok {
				return k, nil
			}
		}
		return "", fmt.Errorf("pnpm-lock.yaml: no snapshot of %s@%s", name, version)
	}
	for _, b := range npmBundles {
		imp, ok := l.Importers[b.importer]
		if !ok {
			return nil, fmt.Errorf("pnpm-lock.yaml: no importer %s", b.importer)
		}
		seen := map[string]bool{} // snapshot keys: name@version(peers)
		mark := func(k string) {
			seen[k] = true
			id, _, _ := strings.Cut(k, "(")
			if w := where[id]; len(w) == 0 || w[len(w)-1] != b.name {
				where[id] = append(w, b.name)
			}
		}
		var add func(name, version string) error
		add = func(name, version string) error {
			k, err := key(name, version)
			if err != nil || seen[k] {
				return err
			}
			mark(k)
			s := l.Snapshots[k]
			for _, deps := range []map[string]string{s.Dependencies, s.OptionalDependencies} {
				for n, v := range deps {
					if err := add(n, v); err != nil {
						return err
					}
				}
			}
			return nil
		}
		for n, d := range imp.Dependencies {
			if err := add(n, d.Version); err != nil {
				return nil, err
			}
		}
		for _, path := range b.runtimes {
			k, err := key(path[0], imp.DevDependencies[path[0]].Version)
			for _, n := range path[1:] {
				if err == nil {
					k, err = key(n, l.Snapshots[k].Dependencies[n])
				}
			}
			if err != nil {
				return nil, err
			}
			mark(k)
		}
	}
	return where, nil
}

// npmPackages reads the license files from node_modules/.pnpm (pnpm install).
func npmPackages() ([]component, error) {
	b, err := os.ReadFile("pnpm-lock.yaml")
	if err != nil {
		return nil, err
	}
	var lock pnpmLock
	if err := yaml.Unmarshal(b, &lock); err != nil {
		return nil, fmt.Errorf("pnpm-lock.yaml: %w", err)
	}
	if v := lock.Importers["apps/desktop"].DevDependencies["@tauri-apps/cli"].Version; v != gstPluginCLI {
		fmt.Fprintf(os.Stderr, "notices: warning: @tauri-apps/cli %s: check the version of its GStreamer plugin and update upstream.go\n", v)
	}
	where, err := lock.bundled()
	if err != nil {
		return nil, err
	}
	var pkgs []component
	for id, bundles := range where {
		c, err := npmPackage(id)
		if err != nil {
			return nil, err
		}
		c.where = strings.Join(bundles, ", ")
		pkgs = append(pkgs, *c)
	}
	sortComponents(pkgs)
	return pkgs, nil
}

func npmPackage(id string) (*component, error) {
	at := strings.LastIndex(id, "@")
	c := &component{name: id[:at], version: id[at+1:]}
	dirs, err := filepath.Glob("node_modules/.pnpm/*/node_modules/" + c.name) // pnpm shortens the directory names on Windows
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		var p struct {
			Version, License string
			Repository       any
		}
		b, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, fmt.Errorf("%s: %w", dir, err)
		}
		if p.Version != c.version {
			continue
		}
		c.license = p.License
		c.source = fmt.Sprintf("https://registry.npmjs.org/%s/-/%s-%s.tgz", c.name, filepath.Base(c.name), c.version)
		if err := c.addDir(dir); err != nil {
			return nil, err
		}
		if c.name == "vite" { // LICENSE.md goes on with the dependencies of the build tool, which do not reach the output
			for i, t := range c.texts {
				c.texts[i], _, _ = strings.Cut(t, "\n# Licenses of bundled dependencies")
			}
		}
		if len(c.texts) == 0 {
			repo, _ := p.Repository.(string)
			if m, ok := p.Repository.(map[string]any); ok {
				repo, _ = m["url"].(string)
			}
			if err := c.fromUpstream(repo, c.name+" "+c.version); err != nil {
				return nil, err
			}
		}
		return c, c.addExtras()
	}
	return nil, fmt.Errorf("%s is not in node_modules: run pnpm install --frozen-lockfile", id)
}
