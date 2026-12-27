import { describe, expect, it } from "vitest";
import { ADMIN, call, freshEmail, jsonOf } from "./helpers";

describe("an address is named in the body, not in the path", () => {
  it("takes it from the body when the path says -", async () => {
    const email = freshEmail("body");
    await call("/app/api/signup", { method: "POST", as: email, json: {} });
    const r = await call("/app/api/admin/signups/-/approve", { method: "POST", as: ADMIN, json: { email, name: "Alice" } });
    expect(r.status).toBe(201);
    expect((await jsonOf(await call("/app/api/session", { as: email }))).account).toBeTruthy();
    expect((await call("/app/api/admin/admins/-", { method: "DELETE", as: ADMIN, json: {} })).status).toBe(400);
  });
});
