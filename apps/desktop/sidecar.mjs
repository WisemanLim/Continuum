// Builds the embedded controller as src-tauri/binaries/continuum-desktop-controller-<rust target>[.exe] (Tauri externalBin).
// Not named continuum-controller: the deb/rpm packages of the CLI and of the desktop app both install into /usr/bin.
// usage: pnpm sidecar [universal-apple-darwin]   default: the host target; universal needs both architectures and the joined file
import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";

const root = new URL("../..", import.meta.url);
const file = (target) => `apps/desktop/src-tauri/binaries/continuum-desktop-controller-${target}`;
const run = (cmd, args, env) => execFileSync(cmd, args, { cwd: root, stdio: "inherit", env: { ...process.env, ...env } });
const build = (target, env) => run("go", ["build", "-o", file(target), "./cmd/controller"], { CGO_ENABLED: "0", ...env });

mkdirSync(new URL("apps/desktop/src-tauri/binaries", root), { recursive: true });
if (process.argv[2] === "universal-apple-darwin") {
  build("aarch64-apple-darwin", { GOOS: "darwin", GOARCH: "arm64" });
  build("x86_64-apple-darwin", { GOOS: "darwin", GOARCH: "amd64" });
  run("lipo", ["-create", "-output", file("universal-apple-darwin"), file("aarch64-apple-darwin"), file("x86_64-apple-darwin")]);
} else {
  const host = /^host: (\S+)/m.exec(execFileSync("rustc", ["-vV"], { encoding: "utf8" }))[1];
  build(host + (process.platform === "win32" ? ".exe" : ""));
}
