import { spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { ED25519_CSHARP, installPowerShell } from "../../src/installps";

/**
 * Runs the REAL install.ps1 under pwsh against a local server (no harness-set ErrorActionPreference). Windows-only
 * steps (registry, Task Scheduler, COM) are not reachable here; what matters is that nothing is installed unless the
 * signature check ran and returned true.
 */
const have = (cmd: string) => spawnSync(cmd, ["-h"], { encoding: "utf8" }).error === undefined;
const haveTools = have("pwsh") && spawnSync("openssl", ["pkeyutl", "-help"], { encoding: "utf8" }).stderr.includes("rawin");

const sha = (b: Buffer) => createHash("sha256").update(b).digest("hex");
const CONSOLE = Buffer.concat([Buffer.from("MZ\x90\x00"), Buffer.from("console".repeat(20))]);
const GUI = Buffer.concat([Buffer.from("MZ\x90\x00"), Buffer.from("gui".repeat(20))]);

type Break = "manifest404" | "sig404" | "console404" | "gui404" | "tamperGui" | "readonlyDir";
async function run(opts: { signWith: "good" | "other"; csharp?: string; brk?: Break }) {
  const dir = mkdtempSync(path.join(tmpdir(), "foxsync-psrun-"));
  const sh = (cmd: string, args: string[]) => {
    const r = spawnSync(cmd, args, { cwd: dir, encoding: "utf8" });
    expect(r.status, r.stderr).toBe(0);
  };
  try {
    sh("openssl", ["genpkey", "-algorithm", "ed25519", "-out", "k.pem"]);
    sh("openssl", ["pkey", "-in", "k.pem", "-pubout", "-out", "pub.pem"]);
    sh("openssl", ["genpkey", "-algorithm", "ed25519", "-out", "k2.pem"]);
    const manifest = JSON.stringify({
      version: "9.9.9",
      files: {
        "foxsync-windows-amd64.exe": { sha256: sha(CONSOLE), size: CONSOLE.length },
        "foxsyncw-windows-amd64.exe": { sha256: sha(GUI), size: GUI.length },
      },
    });
    writeFileSync(path.join(dir, "manifest.json"), manifest);
    sh("openssl", ["pkeyutl", "-sign", "-rawin", "-inkey", opts.signWith === "good" ? "k.pem" : "k2.pem", "-in", "manifest.json", "-out", "sig.bin"]);
    sh("openssl", ["base64", "-A", "-in", "sig.bin", "-out", "sig.b64"]);
    const hits: string[] = [];
    const srv = http.createServer((req, res) => {
      hits.push(req.url ?? "");
      const send = (b: Buffer | string) => res.end(b);
      const b = opts.brk;
      if (req.url === "/agent/manifest.json" && b !== "manifest404") return send(manifest);
      if (req.url === "/agent/manifest.json.sig" && b !== "sig404") return send(readFileSync(path.join(dir, "sig.b64")));
      if (req.url === "/agent/9.9.9/foxsync-windows-amd64.exe" && b !== "console404") return send(CONSOLE);
      if (req.url === "/agent/9.9.9/foxsyncw-windows-amd64.exe" && b !== "gui404") return send(b === "tamperGui" ? Buffer.concat([GUI, Buffer.from("x")]) : GUI);
      res.statusCode = 404;
      res.end();
    });
    await new Promise<void>((r) => srv.listen(0, "127.0.0.1", r));
    const origin = `http://127.0.0.1:${(srv.address() as AddressInfo).port}`;
    try {
      const pem = readFileSync(path.join(dir, "pub.pem"), "utf8");
      writeFileSync(path.join(dir, "install.ps1"), await installPowerShell(`${origin}/install.ps1`, pem, opts.csharp).text());
      const local = path.join(dir, "local");
      if (opts.brk === "readonlyDir") {
        // the install folder exists and cannot be written to: moving the programs into it must fail
        mkdirSync(path.join(local, "foxsync"), { recursive: true });
        chmodSync(path.join(local, "foxsync"), 0o555);
      }
      const r = await new Promise<{ status: number | null; out: string }>((resolve) => {
        // async spawn: the test server lives in this process and must keep answering while pwsh runs
        const p = spawn("pwsh", ["-NoProfile", "-NonInteractive", "-File", "install.ps1"], {
          cwd: dir,
          env: { PATH: process.env.PATH ?? "", HOME: dir, OS: "Windows_NT", LOCALAPPDATA: local, FOXSYNC_NO_GUI: "1" },
        });
        let out = "";
        p.stdout.on("data", (d) => (out += d));
        p.stderr.on("data", (d) => (out += d));
        const t = setTimeout(() => p.kill("SIGKILL"), 90_000);
        p.on("close", (status) => {
          clearTimeout(t);
          resolve({ status, out });
        });
      });
      return { ...r, hits, installed: existsSync(path.join(local, "foxsync")), console: existsSync(path.join(local, "foxsync", "foxsync.exe")), gui: existsSync(path.join(local, "foxsync", "foxsyncw.exe")) };
    } finally {
      srv.close();
      try {
        chmodSync(path.join(dir, "local", "foxsync"), 0o755);
      } catch {
        /* not created */
      }
    }
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

describe.skipIf(!haveTools)("install.ps1 runs fail closed (real script under pwsh)", () => {
  it("installs both programs when the signature is good (the harness itself works)", async () => {
    const r = await run({ signWith: "good" });
    expect(r.out).toContain("release signature verified");
    expect(r.console && r.gui, r.out).toBe(true);
  }, 120_000);

  it("installs nothing when the signature is from another key (Verify returns false)", async () => {
    const r = await run({ signWith: "other" });
    expect(r.out).toContain("INVALID");
    expect(r.status).not.toBe(0);
    expect(r.installed).toBe(false);
    expect(r.hits.some((h) => h.endsWith(".exe"))).toBe(false); // not even downloaded
  }, 120_000);

  it("installs nothing when the verifier does not compile (Add-Type fails)", async () => {
    const r = await run({ signWith: "good", csharp: "public class Broken { this does not compile" });
    expect(r.out).toContain("could not be checked");
    expect(r.status).not.toBe(0);
    expect(r.installed).toBe(false);
    expect(r.hits.some((h) => h.endsWith(".exe"))).toBe(false);
  }, 120_000);

  it("installs nothing when the verifier type is missing", async () => {
    const r = await run({ signWith: "good", csharp: ED25519_CSHARP.replace("FoxEd25519", "SomethingElse") });
    expect(r.out).toContain("could not be checked");
    expect(r.installed).toBe(false);
    expect(r.hits.some((h) => h.endsWith(".exe"))).toBe(false);
  }, 120_000);

  // A verifier that fails only for real input (not on an empty message) must not slip through as "no error".
  it("installs nothing when Verify throws for the real manifest", async () => {
    const throwing = ED25519_CSHARP.replace("public static bool Verify(byte[] publicKey, byte[] message, byte[] signature)\n    {", "public static bool Verify(byte[] publicKey, byte[] message, byte[] signature)\n    {\n        if (message.Length > 0) throw new System.InvalidOperationException(\"boom\");");
    expect(throwing).not.toBe(ED25519_CSHARP);
    const r = await run({ signWith: "good", csharp: throwing });
    expect(r.out).toContain("could not be checked");
    expect(r.status).not.toBe(0);
    expect(r.installed).toBe(false);
    expect(r.hits.some((h) => h.endsWith(".exe"))).toBe(false);
  }, 120_000);

  it.each([
    ["manifest404", "could not download the release manifest"],
    ["sig404", "signature is missing"],
  ] as const)("installs nothing and downloads no program when %s", async (brk, msg) => {
    const r = await run({ signWith: "good", brk });
    expect(r.out).toContain(msg);
    expect(r.status).not.toBe(0);
    expect(r.installed).toBe(false);
    expect(r.hits.some((h) => h.endsWith(".exe"))).toBe(false);
  }, 120_000);

  it.each([
    ["console404", "foxsync-windows-amd64.exe"],
    ["gui404", "foxsyncw-windows-amd64.exe"],
  ] as const)("installs neither program when %s", async (brk) => {
    const r = await run({ signWith: "good", brk });
    expect(r.status).not.toBe(0);
    expect(r.installed).toBe(false);
  }, 120_000);

  it("installs neither program when one download was tampered with", async () => {
    const r = await run({ signWith: "good", brk: "tamperGui" });
    expect(r.out).toContain("checksum mismatch");
    expect(r.status).not.toBe(0);
    expect(r.installed).toBe(false);
  }, 120_000);

  it.skipIf(typeof process.getuid === "function" && process.getuid() === 0)("stops when the programs cannot be moved into the install folder", async () => {
    const r = await run({ signWith: "good", brk: "readonlyDir" });
    expect(r.status).not.toBe(0);
    expect(r.console).toBe(false);
    expect(r.gui).toBe(false);
    expect(r.out).not.toContain("installed; ");
  }, 120_000);
});
