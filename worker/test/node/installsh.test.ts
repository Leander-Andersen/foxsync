import { spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { installScript } from "../../src/install";

const PEM = "-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEAQ9IseBtpa/YzefOvwJHBc5rENAbclbUNCefSc/QEXl8=\n-----END PUBLIC KEY-----\n";

/**
 * Runs the real install.sh with a fake curl (serves a manifest, never the network) and a fake openssl first on PATH.
 * The binary download must never happen when the signature cannot be verified.
 */
async function run(opts: { pubkey: string; openssl: "none" | "old" }) {
  const dir = mkdtempSync(path.join(tmpdir(), "foxsync-installsh-"));
  try {
    const bin = path.join(dir, "bin");
    const home = path.join(dir, "home");
    mkdirSync(bin);
    mkdirSync(home);
    const script = path.join(dir, "install.sh");
    writeFileSync(script, await installScript("http://localhost:1/install.sh", opts.pubkey).text());
    const log = path.join(dir, "curl.log");
    writeFileSync(
      path.join(bin, "curl"),
      `#!/bin/sh\nfor a in "$@"; do last="$a"; done\necho "$last" >> '${log}'\nwhile [ $# -gt 0 ]; do if [ "$1" = -o ]; then out="$2"; fi; shift; done\ncase "$last" in\n*manifest.json) printf '{"version":"9.9.9","files":{"foxsync-linux-amd64":{"sha256":"${"0".repeat(64)}"}}}' > "$out";;\n*) echo BINARY > "$out";;\nesac\n`,
    );
    chmodSync(path.join(bin, "curl"), 0o755);
    // an openssl that cannot do ed25519 file verification (no "rawin" in pkeyutl -help), like OpenSSL 1.1
    if (opts.openssl === "old") {
      writeFileSync(path.join(bin, "openssl"), "#!/bin/sh\necho 'Usage: pkeyutl [options]'\nexit 0\n");
      chmodSync(path.join(bin, "openssl"), 0o755);
    }
    // no openssl at all: a PATH that only has the fake curl and the tools the script needs, symlinked individually
    let PATHV = `${bin}:/usr/bin:/bin`;
    if (opts.openssl === "none") {
      const tools = path.join(dir, "tools");
      mkdirSync(tools);
      for (const t of ["sh", "uname", "mktemp", "tr", "sed", "grep", "cut", "printf", "printenv", "rm", "mkdir", "chmod", "mv", "cat", "dirname", "sha256sum", "env"]) {
        for (const d of ["/usr/bin", "/bin"]) {
          if (existsSync(path.join(d, t))) {
            spawnSync("ln", ["-s", path.join(d, t), path.join(tools, t)]);
            break;
          }
        }
      }
      PATHV = `${bin}:${tools}`;
    }
    const r = spawnSync("/bin/sh", [script], { env: { PATH: PATHV, HOME: home }, encoding: "utf8" });
    const curlLog = existsSync(log) ? (await import("node:fs")).readFileSync(log, "utf8") : "";
    return { status: r.status, out: r.stdout + r.stderr, curlLog, installed: existsSync(path.join(home, ".local/bin/foxsync")) };
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

// install.sh is the Linux installer and runs under /bin/sh, which Windows does not have
describe.skipIf(process.platform === "win32")("install.sh fails closed", () => {
  it("refuses with a clear message when openssl is too old to verify the signature", async () => {
    const r = await run({ pubkey: PEM, openssl: "old" });
    expect(r.status).not.toBe(0);
    expect(r.out).toContain("OpenSSL 3 or newer is required");
    expect(r.out).toContain("Refusing to install an unverified binary");
    expect(r.curlLog).not.toContain("foxsync-linux-amd64");
    expect(r.installed).toBe(false);
  });

  it("refuses when openssl is not installed at all", async () => {
    const r = await run({ pubkey: PEM, openssl: "none" });
    expect(r.status).not.toBe(0);
    expect(r.out).toContain("OpenSSL 3 or newer is required");
    expect(r.installed).toBe(false);
  });

  it("refuses when the server has no release key", async () => {
    const r = await run({ pubkey: "", openssl: "old" });
    expect(r.status).not.toBe(0);
    expect(r.out).toContain("no release signing key");
    expect(r.installed).toBe(false);
  });
});
