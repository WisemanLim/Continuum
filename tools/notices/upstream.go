package main

import (
	"embed"
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
)

// licenses/ holds texts that the packages themselves do not ship:
//
//	<project>/  license files of the upstream repository, at the commit or tag the package was published from
//	rust-std/   <component>-<file> for the Rust standard library, taken from Rust 1.100.1
//	gst-plugin-tauri/  <crate>-<file> for the GStreamer plugin that the Tauri CLI adds, at release v0.0.2
//	spdx/       standard MIT text without its copyright placeholder, for projects that ship no text at all
//
//go:embed licenses
var licenses embed.FS

type upstream struct {
	origin  string   // where the files come from, printed in the notices
	files   []string // under licenses/
	checked []string // commits (crates) or versions (npm, extras) the files were compared with
}

// upstreams: packages published without a license file, by GitHub repository.
var upstreams = map[string]upstream{
	"OpenByteDev/dlopen2": {
		"https://github.com/OpenByteDev/dlopen2/blob/cc80e4a0a90d499b677fdf7743699b4b3a43a989/LICENSE",
		[]string{"dlopen2/LICENSE"}, []string{"cc80e4a0a90d499b677fdf7743699b4b3a43a989"}},
	"dropbox/rust-alloc-no-stdlib": {
		"https://github.com/dropbox/rust-alloc-no-stdlib/blob/0a81fd6928ea3b33c8cd484aa4575d50ffb98012/LICENSE",
		[]string{"rust-alloc-no-stdlib/LICENSE"}, []string{"0a81fd6928ea3b33c8cd484aa4575d50ffb98012"}},
	"madsmtm/objc2": { // names the licenses but has neither their texts nor a copyright line
		"https://github.com/madsmtm/objc2/blob/7b1abfd750a2cacaea71d6a56ecfb83cb7de560b/LICENSE.md, plus the standard MIT text (no copyright line upstream)",
		[]string{"objc2/LICENSE.md", "spdx/MIT.txt"},
		[]string{"7b1abfd750a2cacaea71d6a56ecfb83cb7de560b", "8852b424193ca41602281b3d7540d7c8ed51e49a",
			"8d214f5477365ffcbcbb7de058c86ed9a518efb7", "b4167b582b2f75f9a1be75495c41b765344fd03c"}},
	"wravery/webview2-rs": {
		"https://github.com/wravery/webview2-rs/blob/edc2caf886175ccaebe86078c9cfe1ae2a187328/LICENSE",
		[]string{"webview2-rs/LICENSE"}, []string{"edc2caf886175ccaebe86078c9cfe1ae2a187328"}},
	"wxt-dev/wxt": {
		"https://github.com/wxt-dev/wxt/blob/wxt-v0.21.5/LICENSE",
		[]string{"wxt/LICENSE"}, []string{"wxt 0.21.5", "@wxt-dev/browser 0.3.4"}},
}

// extras: third-party code inside a package that the package's own license files do not mention.
var extras = map[string]upstream{
	"webview2-com-sys": {
		"contains WebView2LoaderStatic.lib of the Microsoft WebView2 SDK 1.0.3800.47 (BSD-3-Clause), linked into the Windows app",
		[]string{"webview2-sdk/LICENSE.txt", "webview2-sdk/NOTICE.txt"}, []string{"webview2-com-sys 0.39.1"}},
	"vite": {
		"its modulepreload polyfill is adapted from https://github.com/guybedford/es-module-shims (MIT)",
		[]string{"es-module-shims/LICENSE"}, []string{"vite 8.4.4"}},
}

// use adds the texts of u to c. A version that nobody compared yet is only a warning, so dependency updates pass.
func (u upstream) use(c *component, id string) error {
	if !slices.Contains(u.checked, id) {
		fmt.Fprintf(os.Stderr, "notices: warning: %s %s (%s): compare its license with tools/notices/licenses/%s and update upstream.go\n",
			c.name, c.version, id, path.Dir(u.files[0]))
	}
	for _, f := range u.files {
		b, err := licenses.ReadFile("licenses/" + f)
		if err != nil {
			return err
		}
		c.texts = append(c.texts, clean(b))
	}
	return nil
}

// fromUpstream fills in the license of a package that ships none.
func (c *component) fromUpstream(repoURL, id string) error {
	_, repo, _ := strings.Cut(strings.TrimSuffix(repoURL, ".git"), "github.com/")
	if parts := strings.Split(repo, "/"); len(parts) > 2 {
		repo = strings.Join(parts[:2], "/")
	}
	u, ok := upstreams[repo]
	if !ok {
		return nil // reported as missing
	}
	note := "no license file in the package; text from " + u.origin
	if slices.ContainsFunc(u.files, func(f string) bool { return strings.HasPrefix(f, "spdx/") }) {
		authors := strings.Join(c.authors, ", ")
		if authors == "" {
			authors = "none"
		}
		note += "; authors declared by the package: " + authors
	}
	c.notes = append(c.notes, note)
	return u.use(c, id)
}

func (c *component) addExtras() error {
	u, ok := extras[c.name]
	if !ok {
		return nil
	}
	c.notes = append(c.notes, u.origin)
	return u.use(c, c.name+" "+c.version)
}

// prebuilt lists compiled Rust code in the desktop app that Cargo.lock does not name. The texts are in licenses/<dir>/.
var prebuilt = []struct {
	dir string
	component
}{
	{"rust-std", component{name: "Rust standard library", version: "1.100.1", license: "MIT OR Apache-2.0", where: "Linux, macOS, Windows",
		notes: []string{"with the crates it contains (used under MIT) and Unicode data; https://github.com/rust-lang/rust"}}},
	{"gst-plugin-tauri", component{name: "gst-plugin-tauri", version: "0.0.2", license: "MIT OR Apache-2.0", where: "Linux",
		notes: []string{"libgsttauriasset.so, which the Tauri CLI " + gstPluginCLI + " adds to the Linux bundles; https://github.com/tauri-apps/tauri-gstreamer-plugin. " +
			"It contains these crates, all used under MIT: atomic_refcell 0.1.14, bitflags 2.13.2, cfg-if 1.0.5, either 1.18.0, futures-channel 0.3.34, futures-core 0.3.34, futures-executor 0.3.34, futures-task 0.3.34, futures-util 0.3.34, gio-sys 0.22.9, glib 0.22.10, glib-sys 0.22.9, gobject-sys 0.22.9, gstreamer 0.25.4, gstreamer-base 0.25.4, gstreamer-base-sys 0.25.4, gstreamer-sys 0.25.4, itertools 0.15.0, kstring 2.0.5, libc 0.2.190, memchr 2.8.3, muldiv 1.0.1, num-integer 0.1.47, num-rational 0.4.2, num-traits 0.2.19, option-operations 0.6.1, percent-encoding 2.3.2, pin-project-lite 0.2.17, slab 0.4.12, smallvec 1.16.2, static_assertions 1.1.0, thiserror 2.0.21"}}},
}

// gstPluginCLI is the @tauri-apps/cli version whose embedded plugin was checked
// (crates/tauri-bundler/src/bundle/linux/gst-plugin/README.md in tauri).
const gstPluginCLI = "2.13.1"

func prebuiltComponents() ([]component, error) {
	var all []component
	for _, p := range prebuilt {
		dir := "licenses/" + p.dir
		files, err := licenses.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			b, err := licenses.ReadFile(dir + "/" + f.Name())
			if err != nil {
				return nil, err
			}
			p.texts = append(p.texts, clean(b))
		}
		all = append(all, p.component)
	}
	return all, nil
}
