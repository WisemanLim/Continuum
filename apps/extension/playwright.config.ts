// Extension E2E: load .output/chrome-mv3 into Chromium and talk to a real Controller (T1 remote console).
import { defineConfig } from "@playwright/test";
import { createHash } from "node:crypto";
import { mkdtempSync, realpathSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const work = mkdtempSync(join(tmpdir(), "continuum-ext-"));
const here = realpathSync(dirname(fileURLToPath(import.meta.url)));

// Chromium derives an unpacked extension's id from its absolute path; the Controller only allows listed ids.
function unpackedId(p: string) {
  const h = createHash("sha256").update(p).digest("hex").slice(0, 32);
  return [...h].map((c) => String.fromCharCode("a".charCodeAt(0) + parseInt(c, 16))).join("");
}
const extensionIds = [".output", ".output-t3"].map((d) => unpackedId(resolve(here, d, "chrome-mv3"))).join(",");

export default defineConfig({
  testDir: "./e2e",
  timeout: 60_000,
  workers: 1,
  reporter: [["list"]],
  outputDir: "../../test/impl/9/logs/playwright",
  webServer: {
    command: "go run ../../cmd/controller",
    url: "http://127.0.0.1:18091/healthz",
    timeout: 120_000,
    env: { ENV: "ext-e2e", CONTINUUM_SECRETS: "file", CONTINUUM_SECRETS_DIR: join(work, "secrets"), CONTROLLER_ADDR: "127.0.0.1:18091", CONTINUUM_EXTENSION_IDS: extensionIds, DATABASE_URL: `sqlite:///${join(work, "ext.db")}` },
  },
});
