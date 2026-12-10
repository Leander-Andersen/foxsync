import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { ED25519_CSHARP, installPowerShell } from "../../src/installps";

const PEM = "-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEAQ9IseBtpa/YzefOvwJHBc5rENAbclbUNCefSc/QEXl8=\n-----END PUBLIC KEY-----\n";
const have = (cmd: string) => spawnSync(cmd, ["-h"], { encoding: "utf8" }).error === undefined;
const haveTools = have("pwsh") && spawnSync("openssl", ["pkeyutl", "-help"], { encoding: "utf8" }).stderr.includes("rawin");

describe("install.ps1 rendering", () => {
  it("fills in the origin and the key, leaves no placeholder, and keeps the shell-hostile characters out", async () => {
    const s = await installPowerShell("https://sync.example.org/install.ps1", PEM).text();
    expect(s).toContain("$Origin = 'https://sync.example.org'");
    expect(s).toContain("MCowBQYDK2VwAyEAQ9IseBtpa/YzefOvwJHBc5rENAbclbUNCefSc/QEXl8=");
    expect(s).toContain("public static class FoxEd25519");
    expect(s).not.toMatch(/@(ORIGIN|PUBKEY_PEM|ED25519_CSHARP)@/);
    // it must verify before it downloads the program, and fail closed
    expect(s.indexOf("[FoxEd25519]::Verify")).toBeLessThan(s.indexOf("DownloadFile"));
    expect(s).toContain("refusing to install");
    // both programs are downloaded and checked before the first one is moved into place
    expect(s).toContain("foxsync-windows-amd64.exe");
    expect(s).toContain("foxsyncw-windows-amd64.exe");
    expect(s.lastIndexOf("DownloadFile")).toBeLessThan(s.indexOf("Move-Item -LiteralPath $target"));
    expect(s.indexOf("$got -ne $p.Want")).toBeLessThan(s.indexOf("Move-Item -LiteralPath $target"));
  });

  it("serves an empty key as an empty here-string (the script then refuses to install)", async () => {
    const s = await installPowerShell("https://sync.example.org/install.ps1", "").text();
    expect(s).toContain("$PubKeyPem = @'\n\n'@");
  });

  it("refuses an origin that could break out of the quoted string", () => {
    expect(() => installPowerShell("https://evil.example.org'; calc; '/install.ps1", PEM)).toThrow();
  });
});

describe.skipIf(!have("pwsh"))("install.ps1 syntax", () => {
  it("parses without errors", async () => {
    const dir = mkdtempSync(path.join(tmpdir(), "foxsync-psparse-"));
    try {
      writeFileSync(path.join(dir, "install.ps1"), await installPowerShell("https://sync.example.org/install.ps1", PEM).text());
      const cmd = "$e = $null; $t = $null; [void][System.Management.Automation.Language.Parser]::ParseFile('install.ps1', [ref]$t, [ref]$e); if ($e.Count -gt 0) { $e | ForEach-Object { $_.Message + ' at line ' + $_.Extent.StartLineNumber }; exit 1 }";
      const r = spawnSync("pwsh", ["-NoProfile", "-NonInteractive", "-Command", cmd], { cwd: dir, encoding: "utf8" });
      expect(r.status, r.stdout + r.stderr).toBe(0);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 60_000);
});

describe.skipIf(!haveTools)("Ed25519 verifier in the installer (needs pwsh and openssl 3)", () => {
  it("accepts a good OpenSSL signature and rejects a changed manifest, a changed signature and another key", () => {
    const dir = mkdtempSync(path.join(tmpdir(), "foxsync-ps-"));
    try {
      const sh = (cmd: string, args: string[]) => {
        const r = spawnSync(cmd, args, { cwd: dir, encoding: "utf8" });
        expect(r.status, r.stderr).toBe(0);
      };
      sh("openssl", ["genpkey", "-algorithm", "ed25519", "-out", "k.pem"]);
      sh("openssl", ["pkey", "-in", "k.pem", "-pubout", "-outform", "DER", "-out", "pub.der"]);
      sh("openssl", ["genpkey", "-algorithm", "ed25519", "-out", "k2.pem"]);
      sh("openssl", ["pkey", "-in", "k2.pem", "-pubout", "-outform", "DER", "-out", "pub2.der"]);
      writeFileSync(path.join(dir, "manifest.json"), '{"version":"9.9.9","files":{}}\n');
      sh("openssl", ["pkeyutl", "-sign", "-rawin", "-inkey", "k.pem", "-in", "manifest.json", "-out", "sig.bin"]);
      writeFileSync(path.join(dir, "ed.cs"), ED25519_CSHARP);
      writeFileSync(
        path.join(dir, "t.ps1"),
        `$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition (Get-Content -Raw ed.cs)
$pub = [IO.File]::ReadAllBytes('pub.der'); $k = New-Object byte[] 32; [Array]::Copy($pub, 12, $k, 0, 32)
$pub2 = [IO.File]::ReadAllBytes('pub2.der'); $k2 = New-Object byte[] 32; [Array]::Copy($pub2, 12, $k2, 0, 32)
$m = [IO.File]::ReadAllBytes('manifest.json'); $s = [IO.File]::ReadAllBytes('sig.bin')
$m2 = [byte[]]$m.Clone(); $m2[10] = $m2[10] -bxor 1
$s2 = [byte[]]$s.Clone(); $s2[5] = $s2[5] -bxor 1
$s3 = [byte[]]$s.Clone(); $s3[40] = $s3[40] -bxor 1
Write-Output ('good=' + [FoxEd25519]::Verify($k, $m, $s))
Write-Output ('manifest=' + [FoxEd25519]::Verify($k, $m2, $s))
Write-Output ('sigR=' + [FoxEd25519]::Verify($k, $m, $s2))
Write-Output ('sigS=' + [FoxEd25519]::Verify($k, $m, $s3))
Write-Output ('otherkey=' + [FoxEd25519]::Verify($k2, $m, $s))
Write-Output ('short=' + [FoxEd25519]::Verify($k, $m, (New-Object byte[] 10)))
`,
      );
      const r = spawnSync("pwsh", ["-NoProfile", "-NonInteractive", "-File", "t.ps1"], { cwd: dir, encoding: "utf8" });
      expect(r.status, r.stdout + r.stderr).toBe(0);
      expect(r.stdout).toContain("good=True");
      for (const bad of ["manifest", "sigR", "sigS", "otherkey", "short"]) expect(r.stdout).toContain(`${bad}=False`);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 120_000);
});
