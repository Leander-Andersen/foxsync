import { describe, expect, it } from "vitest";
import { installPowerShell } from "../../src/installps";

describe("install.ps1", () => {
  it("only says where the installer is, and fails", async () => {
    const s = await installPowerShell("https://sync.example.org/install.ps1").text();
    expect(s.trim().split("\n")).toHaveLength(1);
    expect(s).toMatch(/^throw '.*https:\/\/sync\.example\.org\/app\/#\/devices'/);
    expect(s).not.toMatch(/irm|iex|Invoke-|DownloadFile|DownloadData|Start-Process/i);
  });

  it("refuses an origin that could break out of the quoted string", () => {
    expect(() => installPowerShell("https://evil.example.org'; calc; '/install.ps1")).toThrow();
  });
});
