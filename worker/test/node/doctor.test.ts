import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { doctorPowerShell, doctorShell } from "../../src/doctor";

// The Worker serves the field check scripts straight from agent/scripts: one source of truth, no generated copy.
const scripts = path.join(import.meta.dirname, "../../../agent/scripts");
const have = (cmd: string) => spawnSync(cmd, ["-h"], { encoding: "utf8" }).error === undefined;

describe("doctor scripts are served as they are in the repository", () => {
  it("/doctor.sh is agent/scripts/doctor.sh byte for byte", async () => {
    const r = doctorShell();
    expect(r.headers.get("content-type")).toContain("text/x-shellscript");
    expect(await r.text()).toBe(readFileSync(path.join(scripts, "doctor.sh"), "utf8"));
  });
  it("/doctor.ps1 is agent/scripts/doctor.ps1 byte for byte", async () => {
    const r = doctorPowerShell();
    expect(r.headers.get("content-type")).toContain("text/plain");
    expect(await r.text()).toBe(readFileSync(path.join(scripts, "doctor.ps1"), "utf8"));
  });
  it("the shell script is POSIX sh and changes nothing it should not", async () => {
    const t = await doctorShell().text();
    expect(t.startsWith("#!/bin/sh")).toBe(true);
    const shellOnly = t.replace(/awk '[\s\S]*?\n      '/, "awk"); // the awk program is not shell
    for (const bashism of ["[[ ", "function ", "local ", "echo -e", "<(", "${BASH", "declare ", "mapfile"]) expect(shellOnly).not.toContain(bashism);
    // read-only: no command that writes outside the report file
    for (const w of ["rm -rf", "systemctl --user start", "systemctl --user enable", "foxsync restart", "$FIRST\" sync", "$FIRST\" restart", "$FIRST\" update", "crontab -e", "crontab -r"]) expect(t).not.toContain(w);
  });
  it("the shell script has no syntax error under dash and bash", async () => {
    const t = await doctorShell().text();
    for (const sh of ["dash", "bash"]) {
      if (!have(sh)) continue;
      const r = spawnSync(sh, ["-n"], { input: t, encoding: "utf8" });
      expect(r.status, `${sh}: ${r.stderr}`).toBe(0);
    }
  });
  it.skipIf(!have("pwsh"))("the PowerShell script parses, never calls exit in a pipe, and has no PowerShell 7 only syntax", async () => {
    const t = await doctorPowerShell().text();
    const r = spawnSync(
      "pwsh",
      ["-NoProfile", "-Command", "$e=$null;$t=$null;[void][System.Management.Automation.Language.Parser]::ParseInput($input -join \"`n\",[ref]$t,[ref]$e);if($e.Count){$e|%{$_.ToString()};exit 1}"],
      { input: t, encoding: "utf8" },
    );
    expect(r.status, r.stdout + r.stderr).toBe(0);
    // "exit" only behind the check for a script file: irm | iex must not close the user's window
    const exits = t.split("\n").filter((l) => /^\s*exit\b/.test(l) || /\bexit\s+\$/.test(l));
    expect(exits.length).toBe(1);
    expect(exits[0]).toContain("$PSCommandPath");
    for (const ps7 of ["?? ", " ?? ", "&& ", "||", "?."]) expect(t.replace(/'[^']*'/g, "")).not.toContain(ps7);
    expect(t).not.toMatch(/\$IsWindows|\$isWindows/);
  });
});
