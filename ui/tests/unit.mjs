// Unit tests for the pure UI modules. Run: node --experimental-strip-types tests/unit.mjs (node >= 22.18 strips types by default).
import assert from "node:assert/strict";
import fs from "node:fs";
import { fingerprint, fingerprintMatches, sha256 } from "../src/fingerprint.ts";
import { diffLines, hunks, splitLines } from "../src/diff.ts";
import { missingKeys, problems } from "../src/derive.ts";
import { friendlyError } from "../src/errors.ts";

let n = 0;
const t = (name, fn) => (fn(), n++, console.log("  ok: " + name));

t("sha256 known answers", () => {
  const hex = (u) => Buffer.from(u).toString("hex");
  assert.equal(hex(sha256(new Uint8Array())), "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
  assert.equal(hex(sha256(new TextEncoder().encode("abc"))), "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
  const long = new TextEncoder().encode("a".repeat(1000));
  assert.equal(hex(sha256(long)), "41edece42d63e8d9bf515a9ba6932e1c20cbc9f5a5d134645adb5db1b9737ea3");
});

t("fingerprint vectors identical to the Go implementation", () => {
  const vs = JSON.parse(fs.readFileSync(new URL("./fingerprint-vectors.json", import.meta.url), "utf8"));
  assert.ok(vs.length >= 3);
  for (const v of vs) assert.equal(fingerprint(v.recipient), v.fingerprint, v.recipient);
});

t("fingerprintMatches is lenient about case/dashes and strict otherwise", () => {
  assert.ok(fingerprintMatches("age1test", "4jxa kjcj cdl6 4g5r"));
  assert.ok(fingerprintMatches("age1test", "4JXAKJCJCDL64G5R"));
  assert.ok(!fingerprintMatches("age1test", "4JXA-KJCJ-CDL6-4G5S"));
  assert.ok(!fingerprintMatches("age1test", ""));
});

// apply a diff back: del+eq = a, add+eq = b
const check = (a, b) => {
  const A = splitLines(a), B = splitLines(b);
  const d = diffLines(A, B);
  assert.deepEqual(d.filter((l) => l.op !== "add").map((l) => l.text), A);
  assert.deepEqual(d.filter((l) => l.op !== "del").map((l) => l.text), B);
  for (const l of d) {
    if (l.op !== "add") assert.equal(A[l.a - 1], l.text);
    if (l.op !== "del") assert.equal(B[l.b - 1], l.text);
  }
  return d;
};
t("diff basics", () => {
  const d = check("/* user.js from A */\n", "/* user.js from B */\n");
  assert.deepEqual(d.map((l) => l.op), ["del", "add"]);
  check("", "x\ny\n");
  check("x\ny\n", "");
  check("same\n", "same\n");
  check("a\nb\nc\nd\ne\n", "a\nc\nd\nX\ne\nf\n");
  check("1\n2\n3\n4\n5\n6\n7\n8\n9\n", "0\n2\n3\n5\n6\n7\n8\n10\n");
  const e = check("a\nb\nc", "a\nb\nc\n"); // missing trailing newline is not a line difference
  assert.ok(e.every((l) => l.op === "eq"));
});
t("diff is minimal on a known case", () => {
  const d = check("a\nb\nc\nd\ne\nf\ng\n", "a\nc\nd\nX\nf\ng\n");
  assert.equal(d.filter((l) => l.op !== "eq").length, 3); // -b -e +X
});
t("diff fuzz: reconstructs both sides and never exceeds a+b changes", () => {
  let seed = 12345;
  const rnd = (m) => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff), seed % m);
  for (let i = 0; i < 300; i++) {
    const mk = () => Array.from({ length: rnd(12) }, () => "ln" + rnd(4)).join("\n");
    check(mk(), mk());
  }
});
t("large inputs stay fast and correct", () => {
  const a = Array.from({ length: 1500 }, (_, i) => "line " + i).join("\n");
  const b = a.replace("line 700", "CHANGED").replace("line 1200\n", "");
  const d = check(a, b);
  assert.equal(d.filter((l) => l.op !== "eq").length, 3);
  assert.ok(hunks(d, 2).length === 2);
});
t("long unrelated files fall back without hanging", () => {
  const a = Array.from({ length: 4000 }, (_, i) => "a" + i).join("\n");
  const b = Array.from({ length: 4000 }, (_, i) => "b" + i).join("\n");
  const d = check(a, b);
  assert.equal(d.length, 8000);
});

// ---- multi-user: keys and error wording ----
const dev = (id, name, key_ids) => ({ id, name, created_at: 1, last_seen_at: null, revoked_at: null, key_ids, has_wrapped_key: key_ids.length > 0, variants: [] });
const ovWith = (devices, key_ids, extra = {}) => ({ now: 1_000_000, account: { id: "A", name: "n", primary_key_id: key_ids[0] ?? null, key_ids }, profiles: [], devices, enrollments: [], ...extra });
t("missingKeys lists the account keys a device lacks", () => {
  const o = ovWith([dev("d1", "one", ["K1"]), dev("d2", "two", ["K1", "K2"]), dev("d3", "three", [])], ["K1", "K2"]);
  assert.deepEqual(missingKeys(o, o.devices[0]), ["K2"]);
  assert.deepEqual(missingKeys(o, o.devices[1]), []);
  assert.deepEqual(missingKeys(o, o.devices[2]), ["K1", "K2"]);
  // an account without keys (first device not unlocked yet) misses nothing
  assert.deepEqual(missingKeys(ovWith([dev("d", "x", [])], []), dev("d", "x", [])), []);
  // an older server without key_ids/account info: nothing is claimed
  assert.deepEqual(missingKeys({ now: 1, profiles: [], devices: [], enrollments: [] }, { id: "d", name: "x", variants: [] }), []);
});
t("problems: no key at all vs. missing one key vs. all good", () => {
  const o = ovWith([dev("d1", "one", ["K1"]), dev("d2", "two", []), dev("d3", "three", ["K1", "K2"])], ["K1", "K2"]);
  const ps = problems(o, undefined, 1_000_000).map((p) => p.title);
  assert.ok(ps.includes("one is missing 1 of the account's 2 encryption keys"), ps.join("|"));
  assert.ok(ps.includes("two is approved but has no encryption key yet"));
  assert.ok(!ps.some((x) => x.startsWith("three")));
});
t("problems: local profiles that need a key this computer lacks", () => {
  const o = ovWith([], ["K1"], { keys: { held: [], account_keys: ["K1"], primary_key_id: "K1", has_key: true, added: [], needs: [{ profile_id: "P", name: "Work", key_id: "K1" }] } });
  const p = problems(o).find((x) => x.id === "needkey");
  assert.ok(p && p.title === "1 profile needs a key this computer does not have" && p.detail.startsWith("Work."));
});
t("problems: a linked profile waiting for its first transfer, and bookmarks pending", () => {
  const prof = { id: "P1", name: "Work", layers: {}, deleted_at: null };
  const o = ovWith([], [], {
    profiles: [prof],
    local: [
      { logical_id: "P1", family: "firefox", local_name: "default", path: "/a", in_use: true, guard: null, join: "adopt" },
      { logical_id: "P1", family: "waterfox", local_name: "wf", path: "/b", in_use: false, guard: null, bookmarks_pending: true },
    ],
  });
  const ps = problems(o);
  const j = ps.find((x) => x.id === "j:/a");
  assert.ok(j && j.title === 'Waiting for Firefox to close to join the synced profile "Work"' && j.level === "warn", JSON.stringify(j));
  assert.match(j.detail, /replaces this profile's files with the synced copy/);
  const b = ps.find((x) => x.id === "b:/b");
  assert.ok(b && b.title === 'Bookmarks of "Work" are added after Waterfox has started once' && b.level === "info", JSON.stringify(b));
  assert.equal(problems({ ...o, local: [{ ...o.local[0], join: "merge", in_use: false }] })[0].title, 'Joining the synced profile "Work"');
});
t("friendlyError words the admin and sign-up errors", () => {
  assert.match(friendlyError(409, "last_identity"), /at least one email/);
  assert.match(friendlyError(409, "last_admin"), /last administrator/);
  assert.match(friendlyError(409, "bootstrap_admin"), /server configuration/);
  assert.match(friendlyError(409, "conflict_retry"), /try again/i);
  assert.match(friendlyError(403, "forbidden"), /administrators/);
  assert.match(friendlyError(429, "signup_cooldown", { retry_after_ms: 5 * 3_600_000 }), /in about 5 hours/);
  assert.match(friendlyError(403, "something_new"), /not signed in/);
  assert.match(friendlyError(418, "teapot"), /418 teapot/);
});
t("friendlyError words the quota refusals like the agent does", () => {
  assert.equal(
    friendlyError(429, "quota_exceeded", { quota: "storage_bytes", limit: 20 * 1024 ** 3, used: Math.floor(19.9 * 1024 ** 3) }),
    "Storage quota reached: 19.9 GB of 20 GB. Delete old profiles or ask the administrator.",
  );
  assert.match(friendlyError(429, "quota_exceeded", { quota: "commits_per_day", limit: 2000, used: 2000, retry_after: 7200 }), /2000 syncs today.*in 2 hours/);
  assert.match(friendlyError(429, "quota_exceeded", {}), /usage limit/);
  assert.match(friendlyError(429, "too_many_wrong_codes"), /wrong codes/);
});
console.log(`${n} unit tests passed`);
