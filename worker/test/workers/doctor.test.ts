import { describe, expect, it } from "vitest";
import doctorPs1 from "../../../agent/scripts/doctor.ps1";
import doctorSh from "../../../agent/scripts/doctor.sh";
import { call } from "./helpers";

describe("field check scripts", () => {
  it("/doctor.sh and /doctor.ps1 are public and serve the scripts from agent/scripts", async () => {
    const sh = await call("/doctor.sh");
    expect(sh.status).toBe(200);
    expect(sh.headers.get("cache-control")).toBe("no-cache");
    expect(await sh.text()).toBe(doctorSh);
    const ps = await call("/doctor.ps1");
    expect(ps.status).toBe(200);
    expect(await ps.text()).toBe(doctorPs1);
  });
  it("only GET", async () => {
    expect((await call("/doctor.sh", { method: "POST" })).status).toBe(405);
  });
});
