// Unit tests for what the pages say about a computer's state. Run: node --experimental-strip-types tests/health.mjs
import assert from "node:assert/strict";
import fs from "node:fs";
import { CODES, RECENT_MS, computerState } from "../src/health.ts";
import { cardStates, problems } from "../src/derive.ts";

let n = 0;
const t = (name, fn) => (fn(), n++, console.log("  ok: " + name));
const NOW = 1_900_000_000_000;
const dev = (health, ago = 1000, extra = {}) => ({ id: "d1", name: "DESKTOP", last_seen_at: NOW - ago, health, revoked_at: null, key_ids: [], variants: [], ...extra });
const well = { at: NOW, codes: [] };

t("the agent, the server and the pages list the same codes", () => {
  const read = (f) => fs.readFileSync(new URL(f, import.meta.url), "utf8");
  const go = read("../../agent/internal/health/health.go");
  const agent = [...go.slice(go.indexOf("const (\n\tProgramMissing"), go.indexOf("// Codes is every")).matchAll(/= "([a-z_]+)"/g)].map((m) => m[1]);
  const ts = read("../../worker/src/health.ts");
  const server = [...ts.slice(ts.indexOf("HEALTH_CODES = ["), ts.indexOf("HEALTH_WHY")).matchAll(/"([a-z_]+)"/g)].map((m) => m[1]);
  assert.deepEqual([...agent].sort(), Object.keys(CODES).sort());
  assert.deepEqual([...server].sort(), Object.keys(CODES).sort());
});

t("ok only when heard from lately and nothing is wrong", () => {
  assert.equal(computerState(dev(well), NOW).kind, "ok");
  assert.equal(computerState(dev(well, RECENT_MS + 1), NOW).kind, "away");
  assert.equal(computerState(dev(well, RECENT_MS + 1), NOW).level, "neutral"); // switched off is no fault
  assert.equal(computerState(dev(null), NOW).kind, "unknown"); // an old agent
  assert.equal(computerState(dev(undefined), NOW).kind, "server"); // an old server says nothing
  assert.equal(computerState({ health: well, last_seen_at: null }, NOW).kind, "away");
});

t("what is wrong is said, also after the computer went quiet", () => {
  const s = computerState(dev({ at: NOW, codes: [{ code: "program_missing", since: 1 }, { code: "update_failed", since: 2, why: "blocked" }, { code: "newer_code", since: 3 }] }, RECENT_MS * 10), NOW);
  assert.equal(s.kind, "attention");
  assert.equal(s.level, "bad");
  assert.equal(s.problems.length, 2);
  assert.match(s.problems[1].text, /antivirus/);
  assert.equal(computerState(dev(null, 1000, { too_old_to_sync: true }), NOW).kind, "attention");
});

t("a background sync the person switched off is said, not as a fault", () => {
  const off = computerState(dev({ at: NOW, codes: [{ code: "sync_stopped", since: 1, why: "switched_off" }] }), NOW);
  assert.equal(off.kind, "attention");
  assert.equal(off.level, "warn");
  assert.match(off.problems[0].text, /turned off there, so it does not sync/);
  assert.equal(computerState(dev({ at: NOW, codes: [{ code: "sync_stopped", since: 1 }] }), NOW).level, "bad");
});

const profile = { id: "p1", name: "Work", layers: { common: { head: "s", commits: 1 } } };
const rows = (d) => [{ device: d, state: "synced", v: { profile_id: "p1", family: "firefox", local_name: "a", conflicts: 0, reported_at: NOW } }];
const card = (d) => cardStates(rows(d), profile, { now: NOW });

t("a profile card is green only for a computer known to work", () => {
  assert.equal(card(dev(well))[0].level, "ok");
  assert.equal(card(dev(null))[0].label, "Up to date at last contact");
  assert.equal(card(dev(well, RECENT_MS * 2))[0].level, "info");
  assert.equal(card(dev({ at: NOW, codes: [{ code: "sync_stopped", since: 1 }] }))[0].label, "DESKTOP needs attention");
  assert.equal(card(dev(undefined))[0].level, "ok"); // as before with an old server
});

t("the overview names a computer that needs attention, but not this one", () => {
  const d = dev({ at: NOW, codes: [{ code: "sync_stopped", since: 1 }] });
  const ov = { now: NOW, profiles: [], devices: [d], enrollments: [], account: { key_ids: [] } };
  assert.ok(problems(ov, undefined, NOW).some((p) => p.id === "h:d1" && p.level === "bad"));
  assert.ok(!problems({ ...ov, local: [], device_id: "d1" }, undefined, NOW).some((p) => p.id === "h:d1"));
  assert.ok(!problems({ ...ov, devices: [dev(well, RECENT_MS * 100)] }, undefined, NOW).some((p) => p.id === "h:d1"));
});

console.log(`${n} tests passed`);
