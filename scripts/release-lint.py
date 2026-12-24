#!/usr/bin/env python3
"""Offline checks of the release / supply-chain configuration (FR-R03, R05, S08, X06).

Runs without goreleaser, cosign or network: YAML/JSON/plist/XML parse, cross references (build ids, files,
Dockerfiles), secrets only through ${{ secrets.* }}, no key material in the repository, workflow structure.
Usage: python3 scripts/release-lint.py   (exit 1 on the first class of problems found)
"""
import json
import pathlib
import plistlib
import re
import sys
import xml.etree.ElementTree as ET

import yaml

ROOT = pathlib.Path(__file__).resolve().parent.parent
problems = []
checks = 0


def check(cond, msg):
    global checks
    checks += 1
    if not cond:
        problems.append(msg)


def load_yaml(rel):
    p = ROOT / rel
    check(p.exists(), f"{rel}: missing")
    return yaml.safe_load(p.read_text()) if p.exists() else {}


# ---- goreleaser ----
g = load_yaml(".goreleaser.yaml")
check(g.get("version") == 2, ".goreleaser.yaml: version must be 2")
builds = {b["id"]: b for b in g.get("builds", [])}
check(set(builds) == {"continuum", "controller", "agent"}, f"builds: {sorted(builds)}")
for bid, b in builds.items():
    check((ROOT / b["main"]).is_dir(), f"build {bid}: main {b['main']} not found")
    check("-trimpath" in b.get("flags", []), f"build {bid}: -trimpath missing (reproducible builds)")
    check(any("-buildid=" in l for l in b.get("ldflags", [])), f"build {bid}: -buildid= missing")
    check(b.get("mod_timestamp") == "{{ .CommitTimestamp }}", f"build {bid}: mod_timestamp must be the commit time")
    check(b.get("env") == ["CGO_ENABLED=0"], f"build {bid}: CGO_ENABLED=0 expected")


def ids_ok(section, key="ids"):
    for item in g.get(section, []) or []:
        for i in item.get(key, []) or []:
            check(i in builds, f"{section}: unknown build id {i}")


for s in ("archives", "nfpms", "dockers_v2"):
    ids_ok(s)
for n in g.get("notarize", {}).get("macos", []):
    for i in n.get("ids", []):
        check(i in builds, f"notarize: unknown build id {i}")
    for k, v in {**n.get("sign", {}), **n.get("notarize", {})}.items():
        if k in ("certificate", "password", "issuer_id", "key_id", "key"):
            check(str(v).startswith("{{ .Env."), f"notarize.{k} must come from the CI environment")
for a in g.get("archives", []):
    for f in a.get("files", []):
        if "*" not in f:
            check((ROOT / f).exists() or f == "THIRD_PARTY_NOTICES.md", f"archives.files: {f} not found")
for d in g.get("dockers_v2", []):
    check((ROOT / d["dockerfile"]).exists(), f"dockers_v2: {d['dockerfile']} not found")
    check(all("tolower" in i for i in d.get("images", []) if "GITHUB_REPOSITORY_OWNER" in i), f"dockers_v2 {d['id']}: image names must be lowercase")


def keys(node):
    if isinstance(node, dict):
        return set(node).union(*map(keys, node.values()))
    return set().union(*map(keys, node)) if isinstance(node, list) else set()


check("if" not in keys(g), ".goreleaser.yaml: `if:` exists only in goreleaser Pro, the open-source version rejects the file")
signers = [ROOT / s["cmd"] for s in g.get("signs", []) if s.get("artifacts") == "checksum" and "/" in s.get("cmd", "")]
check(any(p.exists() and p.stat().st_mode & 0o100 and "cosign sign-blob" in p.read_text() for p in signers), "signs: cosign keyless signature of checksums missing")
check({s.get("artifacts") for s in g.get("sboms", [])} >= {"archive", "package"}, "sboms: archives and packages must get an SBOM")
# the license notices must cover every released platform with the same build settings
src = re.search(r"^var targets = \[\]string\{(.*?)^\}", (ROOT / "tools/notices/main.go").read_text(), re.S | re.M)
notice_targets = set(re.findall(r'"(\w+/\w+)"', src.group(1))) if src else set()
for bid, b in builds.items():
    released = {f"{o}/{a}" for o in b.get("goos", []) for a in b.get("goarch", [])}
    check(released == notice_targets, f"build {bid}: goos/goarch differ from targets in tools/notices/main.go: {sorted(released ^ notice_targets)}")
    extra = {"tags", "ignore", "targets", "overrides"} & set(b) or [f for f in b.get("flags", []) if "-tags" in f]
    check(not extra, f"build {bid}: {sorted(extra)} not handled by tools/notices")
check(any("tools/notices" in h for h in g.get("before", {}).get("hooks", [])), "before.hooks: THIRD_PARTY_NOTICES generation missing")
# ... and every artifact must ship them (FR-R07)
NOTICES = "THIRD_PARTY_NOTICES.md"
check(all(NOTICES in a.get("files", []) for a in g.get("archives", [])), f"archives: {NOTICES} missing")
check(all(any(c.get("src") == NOTICES for c in n.get("contents", [])) for n in g.get("nfpms", [])), f"nfpms: {NOTICES} missing")
for d in g.get("dockers_v2", []):
    check(NOTICES in d.get("extra_files", []), f"dockers_v2 {d['id']}: {NOTICES} missing in extra_files")
    check(f"COPY {NOTICES} " in (ROOT / d["dockerfile"]).read_text(), f"{d['dockerfile']}: {NOTICES} not copied")
TAURI = ROOT / "apps/desktop/src-tauri"
tauri = json.loads((TAURI / "tauri.conf.json").read_text())
check(any(k.endswith(f"/{NOTICES}") for k in tauri["bundle"].get("resources", {})), f"tauri.conf.json: {NOTICES} missing in bundle.resources")
check(NOTICES in (ROOT / "apps/extension/wxt.config.ts").read_text(), f"wxt.config.ts: {NOTICES} missing")

# ---- desktop bundle: icons in git, installable next to the CLI package ----
for icon in tauri["bundle"]["icon"]:
    check((TAURI / icon).is_file(), f"tauri.conf.json: {icon} missing (pnpm --filter @continuum/desktop tauri icon assets/icon.svg)")
linux = json.loads((TAURI / "tauri.linux.conf.json").read_text())
name = linux.get("productName", tauri["productName"])  # Tauri names the deb/rpm after productName in kebab case
crate = re.search(r'^name = "(.+)"', (TAURI / "Cargo.toml").read_text(), re.M).group(1)
desktop_bins = {crate} | {b.rsplit("/", 1)[-1] for b in tauri["bundle"]["externalBin"]}
clash = desktop_bins & {b["binary"] for b in builds.values()}
check(not clash, f"/usr/bin/{sorted(clash)} is in both the desktop and the CLI packages")
for n in g.get("nfpms", []):
    check(name.lower().replace(" ", "-") != n["package_name"], f"desktop and CLI packages are both named {n['package_name']}")
    for kind in ("deb", "rpm"):
        files = linux["bundle"]["linux"][kind]["files"]
        check(any(f.endswith(f"/{NOTICES}") for f in files), f"tauri.linux.conf.json: {NOTICES} missing in {kind}.files")
        clash = set(files) & {c["dst"] for c in n.get("contents", [])}
        check(not clash, f"{sorted(clash)} is in both the desktop and the CLI {kind}")

# ---- docker build with the repository as context: COPY sources exist and pass .dockerignore ----
ignore = [l.strip() for l in (ROOT / ".dockerignore").read_text().splitlines() if l.strip() and not l.startswith("#")]


def ignored(path):
    """Docker semantics: patterns are anchored at the root, match a path or its parents, and the last match wins."""
    parts = path.strip("/").split("/")
    prefixes = ["/".join(parts[:i + 1]) for i in range(len(parts))]
    result = False
    for pat in ignore:
        rx = re.escape(pat.lstrip("!").strip("/")).replace(r"\*\*/", "(.*/)?").replace(r"\*\*", ".*").replace(r"\*", "[^/]*").replace(r"\?", "[^/]")
        if any(re.fullmatch(rx, p) for p in prefixes):
            result = not pat.startswith("!")
    return result


for line in re.findall(r"^COPY (?!--from)(.+)$", (ROOT / "Dockerfile").read_text(), re.M):
    for f in [w for w in line.split() if not w.startswith("--")][:-1]:
        check((ROOT / f).exists(), f"Dockerfile: COPY {f}: not found")
        check(f == "." or not ignored(f), f"Dockerfile: COPY {f}: excluded by .dockerignore")
for f in ("apps/web/node_modules/x", "apps/web/dist/x", "apps/desktop/src-tauri/target/x", "apps/web/.env.local", ".env.prod", "node_modules/x", "data/pki/ca.key"):
    check(ignored(f), f".dockerignore: {f} must stay out of the build context")

# ---- controller images serve the web UI (E37) ----
for df in ("Dockerfile", "deploy/release/Dockerfile.controller"):
    t = (ROOT / df).read_text()
    check("CONTINUUM_WEB_DIR=/web" in t and "/web" in t, f"{df}: web UI not copied to /web")
    check("USER 65532" in t or "nonroot" in t, f"{df}: controller image must run as non-root")
ctl = [d for d in g.get("dockers_v2", []) if d.get("id") == "controller"]
check(bool(ctl) and "apps/web/dist" in ctl[0].get("extra_files", []), "dockers_v2 controller: apps/web/dist extra_files missing")

# ---- workflows ----
secret_ref = re.compile(r"\$\{\{\s*secrets\.([A-Z0-9_]+)\s*\}\}")
for wf in ("ci.yml", "release.yml"):
    rel = f".github/workflows/{wf}"
    w = load_yaml(rel)
    text = (ROOT / rel).read_text()
    jobs = w.get("jobs", {})
    check(bool(jobs), f"{rel}: no jobs")
    for jid, j in jobs.items():
        check("runs-on" in j, f"{rel}: job {jid} has no runs-on")
        for i, st in enumerate(j.get("steps", [])):
            check(("uses" in st) != ("run" in st), f"{rel}: {jid} step {i} needs exactly one of uses/run")
            run = st.get("run", "")
            check(not secret_ref.search(run), f"{rel}: {jid} step {i} interpolates a secret into a shell script (use env:)")
        for need in j.get("needs", []) if isinstance(j.get("needs"), list) else [j.get("needs")] if j.get("needs") else []:
            check(need in jobs, f"{rel}: {jid} needs unknown job {need}")
    if wf == "release.yml":
        check(w.get("permissions") == {"contents": "read"}, f"{rel}: default token permissions must be read-only")
        b = jobs.get("binaries", {})
        check(b.get("permissions", {}).get("id-token") == "write", f"{rel}: binaries needs id-token: write (keyless signing)")
        for jid in ("desktop", "extension"):
            check("binaries" in jobs.get(jid, {}).get("needs", []), f"{rel}: {jid} uploads to the release that the binaries job creates (needs:)")
        check("attest-build-provenance" in text, f"{rel}: build provenance attestation missing")
        check("goreleaser" in text and "args: check" in text, f"{rel}: goreleaser check step missing")
        check("tauri-action" in text and "wxt submit" in text, f"{rel}: desktop / extension publishing missing")
        bt = "\n".join(str(s.get("run", "")) for s in jobs.get("binaries", {}).get("steps", []))
        check("@continuum/web build" in bt, f"{rel}: binaries job must build the web UI before goreleaser")
        for jid in ("gate", "desktop", "extension"):
            steps = "\n".join(str(s.get("run", "")) for s in jobs.get(jid, {}).get("steps", []))
            check("tools/notices" in steps, f"{rel}: {jid} must generate the license notices")
        triples = {"ubuntu-22.04": {"x86_64-unknown-linux-gnu"}, "windows-2022": {"x86_64-pc-windows-msvc"},
                   "macos-14": {"aarch64-apple-darwin", "x86_64-apple-darwin"}}
        runners = {m.get("os") for m in jobs.get("desktop", {}).get("strategy", {}).get("matrix", {}).get("include", [])}
        listed = set(re.findall(r'^\t\{"\w+", "([\w-]+)"\},$', (ROOT / "tools/notices/cargo.go").read_text(), re.M))
        check(set().union(*(triples.get(r, {r}) for r in runners)) == listed, f"{rel}: desktop runners {sorted(map(str, runners))} differ from rustTargets in tools/notices/cargo.go")
        used = set(secret_ref.findall(text)) - {"GITHUB_TOKEN"}
        check(len(used) >= 15, f"{rel}: expected the signing / store secrets, got {sorted(used)}")
    else:
        matrix = jobs.get("go", {}).get("strategy", {}).get("matrix", {}).get("os", [])
        check(set(matrix) == {"ubuntu-22.04", "macos-14", "windows-2022"}, f"{rel}: FR-R05 matrix {matrix}")
        check("govulncheck" in text and "repro-check.sh" in text and "tools/notices" in text, f"{rel}: supply-chain job incomplete")
d = load_yaml(".github/dependabot.yml")
check({u["package-ecosystem"] for u in d.get("updates", [])} >= {"gomod", "npm", "cargo", "github-actions"}, "dependabot: ecosystems")

# ---- no key material committed ----
key_pat = re.compile(r"-----BEGIN (?:[A-Z ]*)PRIVATE KEY-----")
skip = {".git", "node_modules", "dist", "target", ".output", ".output-t3", "test", ".docs"}
for p in ROOT.rglob("*"):
    if any(part in skip for part in p.parts) or not p.is_file() or p.stat().st_size > 2_000_000:
        continue
    if p.suffix in {".p12", ".pfx", ".p8", ".jks", ".keystore", ".mobileprovision"}:
        check(False, f"key container committed: {p.relative_to(ROOT)}")
        continue
    try:
        if key_pat.search(p.read_text(errors="ignore")):
            check(p.name.endswith("_test.go"), f"private key in {p.relative_to(ROOT)}")
    except OSError:
        pass

# ---- extension enterprise policy ----
pol = ROOT / "deploy/extension-policy"
cj = json.loads((pol / "chrome-linux.json").read_text())
check(all(";" in e for e in cj["ExtensionInstallForcelist"]), "chrome-linux.json: forcelist entries need id;update_url")
check(cj["NativeMessagingAllowlist"] == ["com.continuum.agent"], "chrome-linux.json: native host allowlist")
mc = plistlib.loads((pol / "continuum-extension.mobileconfig").read_bytes())
check({p["PayloadType"] for p in mc["PayloadContent"]} == {"com.google.Chrome", "com.microsoft.Edge"}, "mobileconfig payloads")
check(len({p["PayloadUUID"] for p in mc["PayloadContent"]} | {mc["PayloadUUID"]}) == 3, "mobileconfig: payload UUIDs must be unique")
up = ET.parse(pol / "updates.xml").getroot()
check(up.tag.endswith("gupdate") and up.find("{http://www.google.com/update2/response}app") is not None, "updates.xml structure")
for reg in ("chrome-windows.reg", "edge-windows.reg"):
    t = (pol / reg).read_bytes()
    check(t.startswith(b"Windows Registry Editor Version 5.00\r\n"), f"{reg}: header / CRLF")
    check(b"ExtensionInstallForcelist" in t and b"EXTENSION_ID;" in t, f"{reg}: forcelist")

print(f"release-lint: {checks} checks, {len(problems)} problem(s)")
for p in problems:
    print("  ✗", p)
sys.exit(1 if problems else 0)
