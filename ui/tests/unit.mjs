// Unit tests for the pure UI modules. Run: node --experimental-strip-types tests/unit.mjs (node >= 22.18 strips types by default).
import assert from "node:assert/strict";
import fs from "node:fs";
import { fingerprint, fingerprintMatches, sha256 } from "../src/fingerprint.ts";
import { diffLines, hunks, splitLines } from "../src/diff.ts";
import { conflictTotal, attentionCount, variantRows, awayNote, calmLine, cardStates, worstState, missingKeys, problems, sortProfiles, stateInfo, tabTitle, variantState } from "../src/derive.ts";
import { parseLog, parseLogLine } from "../src/logparse.ts";
import { friendlyError } from "../src/errors.ts";
import { resolveWithRetry } from "../src/resolveRetry.ts";
import { cutText } from "../src/cut.ts";
import { exactTime, localDate, localTime } from "../src/time.ts";
import { createList, pickRows } from "../src/listcore.ts";
import { parseHash, setQuery } from "../src/store.ts";
import { partsAt, versions } from "../src/versions.ts";
// the reader of user lists and the computers' state have their own files of tests
import "./health.mjs";
import "./csv.mjs";
import { about, detailWords, who } from "../src/views/admin/auditText.ts";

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
  assert.ok(ps.includes("two is connected but has no encryption key yet"));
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
  assert.ok(j && j.title === 'Waiting for Firefox to close to start syncing "Work"' && j.level === "warn", JSON.stringify(j));
  assert.match(j.detail, /replaces this profile's files with the synced copy/);
  const b = ps.find((x) => x.id === "b:/b");
  assert.ok(b && b.title === 'Bookmarks of "Work" are added after Waterfox has started once' && b.level === "info", JSON.stringify(b));
  assert.equal(problems({ ...o, local: [{ ...o.local[0], join: "merge", in_use: false }] })[0].title, 'Starting to sync "Work"');
});
t("friendlyError words the admin and sign-up errors", () => {
  assert.match(friendlyError(409, "last_identity"), /at least one email address/);
  assert.match(friendlyError(409, "last_admin"), /last administrator/);
  assert.match(friendlyError(400, "invalid_quota_bytes"), /from 100 MB to 1 PB/);
  assert.match(friendlyError(404, "no_pending_enrollment"), /last 10 minutes/);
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
    "Storage is full (19.9 GB of 20 GB). Delete profiles you no longer need and choose Delete now in the list of deleted profiles, or ask your administrator for more.",
  );
  assert.match(friendlyError(429, "quota_exceeded", { quota: "commits_per_day", limit: 2000, used: 2000, retry_after: 7200 }), /2000 syncs today.*in 2 hours/);
  assert.match(friendlyError(429, "quota_exceeded", {}), /usage limit/);
  assert.match(friendlyError(429, "too_many_wrong_codes"), /wrong codes/);
});
// ---- 0.10 GUI items
const variant = (o = {}) => ({ profile_id: "P", family: "firefox", local_name: "default", in_use: false, last_push_at: 1000, conflicts: 0, pending_remote: false, guard: null, ...o });
const layer = { head: "h", commits: 1, last_commit_at: 1000 };
const prof = (id, name) => ({ id, name, created_at: 1, deleted_at: null, layers: { common: layer, firefox: layer, waterfox: { head: null, commits: 0 } } });
t("status labels say what is going on and carry a tooltip", () => {
  assert.equal(stateInfo(variant({ pending_remote: true, in_use: true }), "pending").label, "Waiting for browser to close");
  assert.equal(stateInfo(variant({ pending_remote: true }), "pending").label, "Waiting for the latest changes");
  assert.equal(stateInfo(variant(), variantState(variant({ last_push_at: null }))).label, "Waiting for its first sync");
  // a computer that only took over what was there has applied: it is not "never"
  assert.equal(variantState(variant({ last_push_at: null, last_apply_at: 5 })), "synced");
  for (const st of ["conflict", "guard", "pending", "never", "open", "synced"]) {
    const i = stateInfo(variant(), st);
    assert.ok(i.tip.length > 20 && i.label.length > 3 && !["ok", "error", "pending"].includes(i.label.toLowerCase()), st);
  }
});
t("tab title counts profiles needing attention and is plain at zero", () => {
  const good = prof("A", "alpha");
  const bad = prof("B", "beta");
  const dv = { ...dev("d1", "one", []), variants: [variant({ profile_id: "A" }), variant({ profile_id: "B", conflicts: 2 })] };
  const o = ovWith([dv], [], { profiles: [good, bad] });
  assert.equal(attentionCount(o), 1);
  assert.equal(tabTitle(1), "(1) foxsync");
  assert.equal(tabTitle(attentionCount(ovWith([{ ...dv, variants: [variant({ profile_id: "A" })] }], [], { profiles: [good] }))), "foxsync");
});
t("overview sort: by name, last sync, status", () => {
  const mk = (id, name, push, conflicts = 0) => ({ p: prof(id, name), rows: [{ device: dev("d", "d", []), v: variant({ profile_id: id, last_push_at: push, conflicts }), state: variantState(variant({ last_push_at: push, conflicts })) }] });
  const list = [mk("1", "bravo", 500), mk("2", "Alpha", 100), mk("3", "charlie", 900, 1)];
  assert.deepEqual(sortProfiles(list, "name").map((x) => x.p.name), ["Alpha", "bravo", "charlie"]);
  assert.deepEqual(sortProfiles(list, "sync").map((x) => x.p.name), ["charlie", "bravo", "Alpha"]);
  assert.deepEqual(sortProfiles(list, "status").map((x) => x.p.name), ["charlie", "Alpha", "bravo"]);
});
t("sync log lines become table rows; problems are warn and error", () => {
  const a = parseLogLine('ts=2026-12-05T10:00:00Z level=info msg="applied remote changes" profile="01ABC" layers="2"');
  assert.equal(a.profile, "01ABC");
  assert.equal(a.result, "OK");
  assert.equal(a.problem, false);
  assert.equal(a.at, Date.parse("2026-12-05T10:00:00Z"));
  const b = parseLogLine('ts=2026-12-05T10:01:00Z level=warn msg="upload failed" profile="01ABC" family="waterfox" err="timeout: \\"x\\"" retry_in="30s"');
  assert.equal(b.result, "Failed: retrying");
  assert.equal(b.family, "waterfox");
  assert.equal(b.problem, true);
  assert.match(b.detail, /Reason: timeout/);
  assert.match(b.detail, /retrying in 30s/);
  const c = parseLogLine("something odd");
  assert.equal(c.msg, "something odd");
  assert.equal(c.at, null);
  const rows = parseLog([a.raw, "", b.raw]);
  assert.equal(rows.length, 2);
  assert.equal(rows[0].raw, b.raw); // newest first
});

t("overview calm line: 'in sync' only when every card is fine", () => {
  assert.equal(calmLine(["ok", "ok"]).title, "Everything is in sync.");
  assert.equal(calmLine(["ok", "info", "ok"]).title, "2 of 3 profiles are up to date.");
  assert.equal(calmLine(["warn"]).title, "0 of 1 profile is up to date.");
});

// B5: the state must be true with one computer changing, others on, off, never synced
{
  const T = 10_000_000, MIN = 60_000;
  const head = (by, at) => ({ head: "h", commits: 2, last_commit_at: at, last_commit_device_id: by });
  const profile = (by, at) => ({ id: "P", name: "Work", created_at: 1, deleted_at: null, layers: { common: head(by, at), firefox: head("d0", 1000), waterfox: { head: null, commits: 0 } } });
  const pc = (i, v) => ({ ...dev("d" + i, "pc" + i, ["K"]), variants: [variant({ last_push_at: null, last_apply_at: 1000, reported_at: T, ...v })] });
  const see = (devices, p) => {
    const o = ovWith(devices, ["K"], { profiles: [p] });
    o.devices.forEach((d) => d.variants.forEach((v) => (v.profile_id = "P")));
    const rows = variantRows(o, "P");
    return { label: cardStates(rows, p, { now: T }).map((h) => h.label).join("|"), level: cardStates(rows, p, { now: T })[0].level, attention: attentionCount(o), problems: problems(o, undefined, T).length };
  };
  t("two computers, one changes something: up to date once the other has it, else waiting for it by name", () => {
    const p = profile("d0", T - 10 * MIN);
    // the other applied after the change and reported
    assert.equal(see([pc(0, { last_push_at: T - 10 * MIN }), pc(1, { last_apply_at: T - 9 * MIN })], p).label, "Up to date");
    // it never changed anything itself: still up to date (was "A computer has not uploaded yet")
    assert.equal(see([pc(0, {}), pc(1, {})], profile("d0", 1000)).label, "Up to date");
    // switched off since before the change: its old report says nothing waits
    const off = see([pc(0, { last_push_at: T - 10 * MIN }), pc(1, { reported_at: T - 60 * MIN })], p);
    assert.deepEqual(off, { label: "Waiting for pc1", level: "info", attention: 0, problems: 0 });
    // reported just after the change, from a list read before it
    assert.equal(see([pc(0, {}), pc(1, { reported_at: T - 10 * MIN + 20_000 })], p).label, "Waiting for pc1");
    // the same moment, but it has applied since
    assert.equal(see([pc(0, {}), pc(1, { reported_at: T - 10 * MIN + 20_000, last_apply_at: T - 10 * MIN + 10_000 })], p).label, "Up to date");
  });
  t("six computers, one changes something: only those that lack it are waited for", () => {
    const p = profile("d0", T - 10 * MIN);
    const all = [pc(0, { last_push_at: T - 10 * MIN }), pc(1, {}), pc(2, {}), pc(3, {}), pc(4, {}), pc(5, {})];
    assert.equal(see(all, p).label, "Up to date");
    all[2] = pc(2, { reported_at: T - 60 * MIN });
    all[4] = pc(4, { pending_remote: true, in_use: true });
    all[5] = pc(5, { last_apply_at: null });
    assert.equal(see(all, p).label, "Waiting for 3 computers");
    assert.equal(see([all[0], all[5]], p).label, "Waiting for pc5's first sync");
  });
  t("no computer at all is never 'up to date'", () => {
    assert.equal(see([], profile("d0", 1000)).label, "No computer syncs it");
  });
}

// the first layer's resolve moves the second layer's head: the pick is retried once on the fresh snapshot
{
  const c = (id, snapshot) => ({ id, snapshot });
  const stale = new Error("stale");
  const calls = [];
  const run = async (snap, cs) => {
    calls.push([snap, cs.map((x) => x.id)]);
    if (snap === "old") throw stale;
    return { resolved: cs.length };
  };
  const r = await resolveWithRetry([c("a", "old"), c("b", "old")], run, async () => [c("a", "new"), c("b", "new"), c("z", "new")], (e) => e === stale);
  assert.deepEqual(r, { result: { resolved: 2 }, changed: [] });
  assert.deepEqual(calls, [["old", ["a", "b"]], ["new", ["a", "b"]]]);
  assert.deepEqual(await resolveWithRetry([c("a", "old")], run, async () => [], (e) => e === stale), { result: null, changed: [] }); // resolved elsewhere
  await assert.rejects(() => resolveWithRetry([c("a", "old")], async () => { throw new Error("boom"); }, async () => [], (e) => e === stale), /boom/);
  await assert.rejects(() => resolveWithRetry([c("a", "old")], run, async () => [c("a", "old")], (e) => e === stale), /stale/); // a second stale answer is an error
  n++;
  console.log("  ok: a stale resolve is retried once on the re-read snapshot");
}

t("worstState: the worst over all computers, for every pair of states", () => {
  const p = { id: "p", name: "Work", layers: { common: { head: "h" } } };
  const now = 100 * 86_400_000;
  const dev = (id, seen = now) => ({ id, name: id, last_seen_at: seen });
  const v = { conflicts: { conflicts: 1 }, guard: { guard: { flagged: true } }, pending: { pending_remote: true }, never: { last_push_at: null }, open: { in_use: true }, synced: {} };
  const row = (state, id) => ({ device: dev(id), v: { conflicts: 0, guard: null, pending_remote: false, in_use: false, last_push_at: 1, ...v[state === "conflict" ? "conflicts" : state] }, state });
  const rank = ["conflict", "guard", "pending", "never", "open", "synced"];
  const want = { conflict: "Conflict on", guard: "Opened in the wrong browser", pending: "Waiting for", never: "Waiting for", open: "Up to date", synced: "Up to date" };
  for (const a of rank)
    for (const b of rank) {
      const worst = rank[Math.min(rank.indexOf(a), rank.indexOf(b))];
      const got = worstState([row(a, "d1"), row(b, "d2")], p, { now }).label;
      assert.ok(got.startsWith(want[worst]), `${a}+${b}: ${got}`);
    }
  assert.equal(worstState([row("conflict", "d1"), row("conflict", "d2")], p, { now }).label, "Conflict on 2 computers");
  // "locked" beats "in sync", and a conflict beats "locked" while both are said
  assert.equal(worstState([row("synced", "d1")], p, { locked: true, now }).label, "Locked here");
  assert.deepEqual(cardStates([row("conflict", "d1")], p, { locked: true, now }).map((h) => h.label), ["Conflict on 1 computer", "Locked here"]);
  assert.equal(worstState([row("synced", "d1")], p, { paused: "account", now }).label, "Paused");
  assert.equal(worstState([row("synced", "d1")], p, { paused: "here", now }).label, "Paused on this computer");
  assert.equal(worstState([row("synced", "d1")], p, { unlinked: true, now }).label, "Not synced on this computer");
  // no computers
  assert.equal(worstState([], p, { now }).label, "No computer syncs it");
  assert.equal(worstState([], { id: "p", name: "Work", layers: { common: { head: null } } }, { now }).label, "Nothing uploaded yet");
});

t("a computer that is away is no problem unless every computer of the profile is", () => {
  const p = { id: "p", name: "Work", layers: { common: { head: "h" } } };
  const now = 100 * 86_400_000;
  const row = (id, days = 0, conflicts = 0) => ({ device: { id, name: id, last_seen_at: now - days * 86_400_000 }, v: { conflicts, last_push_at: 1 }, state: conflicts ? "conflict" : "synced" });
  const labels = (rows) => cardStates(rows, p, { now }).map((h) => h.label);
  // away only
  assert.deepEqual(labels([row("a", 21), row("b")]), ["Up to date"]);
  assert.equal(awayNote([row("a", 21), row("b")], now), "1 computer away for 21 days");
  assert.equal(awayNote([row("a", 21), row("b", 30), row("c")], now), "2 computers away");
  assert.equal(awayNote([row("a"), row("b")], now), null);
  // away plus a conflict: the problem alone is a state, the note stays
  assert.deepEqual(labels([row("a", 21), row("b", 0, 1)]), ["Conflict on 1 computer"]);
  assert.equal(awayNote([row("a", 21), row("b", 0, 1)], now), "1 computer away for 21 days");
  // all away
  assert.deepEqual(labels([row("a", 30), row("b", 21)]), ["No computer seen for 21 days"]);
  assert.equal(worstState([row("a", 21)], p, { now }).level, "warn");
  assert.equal(awayNote([row("a", 30), row("b", 21)], now), null);
});

t("cutText never splits an emoji or an accented letter", () => {
  assert.equal(cutText("ab\u{1F98A}cd", 3), "ab\u{1F98A}");
  assert.equal(cutText("e\u0301x", 1), "e\u0301");
  assert.equal(cutText("\u{1F468}\u200D\u{1F469}z", 1), "\u{1F468}\u200D\u{1F469}");
  assert.equal(cutText("short", 80), "short");
});

// list.tsx: a fake server whose answers the test releases by hand
{
  const asked = [];
  const fake = (params, cursor) => new Promise((ok, fail) => asked.push({ params, cursor, ok, fail }));
  const page = (rows, next = null, total = rows.length) => ({ rows, next_cursor: next, total });
  const tick = (ms = 0) => new Promise((r) => setTimeout(r, ms));
  let s;
  const list = createList(fake, (x) => (s = x), 30);

  list.set({ q: "" });
  assert.equal(asked.length, 1, "the first load does not wait");
  assert.deepEqual([s.rows, s.loading], [null, true]);
  asked[0].ok(page(["a", "b"], "c2", 5));
  await tick();
  assert.deepEqual([s.rows, s.total, s.next, s.loading], [["a", "b"], 5, "c2", false]);

  list.more();
  list.more(); // a second press while loading asks nothing
  assert.equal(asked.length, 2);
  assert.equal(asked[1].cursor, "c2");
  asked[1].ok(page(["c"], "c3", 5));
  await tick();
  assert.deepEqual(s.rows, ["a", "b", "c"]);

  list.more(); // still on its way when the typing starts
  list.set({ q: "a" });
  list.set({ q: "an" });
  assert.equal(asked.length, 3, "typing waits");
  assert.deepEqual([s.rows, s.loading], [["a", "b", "c"], true], "rows stay while reloading");
  list.more(); // the old cursor does not belong to the new text
  asked[2].ok(page(["late"], null, 1));
  await tick(60);
  assert.equal(asked.length, 4, "one request after the pause");
  assert.deepEqual([asked[3].params, asked[3].cursor], [{ q: "an" }, null]);
  assert.deepEqual(s.rows, ["a", "b", "c"], "the late answer is dropped");

  list.set({ q: "ann" }); // the answer for "an" arrives after that of "ann"
  await tick(60);
  asked[4].ok(page(["ann"]));
  await tick();
  asked[3].ok(page(["andy", "ann"]));
  await tick();
  assert.deepEqual([s.rows, s.loading], [["ann"], false]);

  list.reload();
  asked[5].fail(new Error("offline"));
  await tick();
  assert.deepEqual([s.rows, s.loading, s.error.message], [["ann"], false, "offline"]);
  list.reload();
  list.dispose();
  asked[6].ok(page(["gone"]));
  await tick();
  assert.deepEqual(s.rows, ["ann"]);
  n++;
  console.log("  ok: a list waits for typing, drops late answers, keeps rows and pages with more()");
}

t("the account picker lists at most ten, without the excluded", () => {
  const rows = Array.from({ length: 14 }, (_, i) => ({ id: String(i) }));
  assert.deepEqual(pickRows(rows, ["0", "3"], 10).map((r) => r.id), ["1", "2", "4", "5", "6", "7", "8", "9", "10", "11"]);
});

t("search text and filters live in the address", () => {
  const had = globalThis.location;
  globalThis.location = { hash: "#/admin/accounts", replace(h) { this.hash = h; } };
  try {
    setQuery({ q: "ann & bo?", state: "disabled" });
    let r = parseHash();
    assert.deepEqual([r.path, r.parts, r.query.get("q"), r.query.get("state")], ["/admin/accounts", ["admin", "accounts"], "ann & bo?", "disabled"]);
    setQuery({ q: "", state: null });
    assert.equal(location.hash, "#/admin/accounts");
    location.hash = "#/enroll?code=A?B";
    assert.equal(parseHash().query.get("code"), "A?B");
  } finally {
    globalThis.location = had;
  }
});

t("audit lines are read in words, with names instead of ids", () => {
  const id = "01ARZ3NDEKTSV4RRFFQ69G5FAV";
  const line = (o) => ({ id, at: 0, actor_email: "admin@example.org", action: "account.disable", target: id, detail: null, ...o });
  assert.equal(detailWords("account.quota", { previous: null, quota_bytes: 42949672960 }), "default → 40 GB");
  assert.equal(detailWords("account.update_channel", { from: null, to: "beta" }), "server default → beta");
  assert.equal(detailWords("account.merge", { source: id, identities: 2, devices: 1, profiles: 0 }), "2 addresses, 1 computer, 0 profiles moved");
  assert.equal(detailWords("signup.approve", { account_id: id, new_account: true, was_denied: true }), "as a new account, had been refused");
  assert.equal(detailWords("profile.rename", { name: "New", previous_name: "Old" }), "Old → New");
  assert.equal(detailWords("something.old", { account_id: id, some_count: 3, nested: { a: 1 } }), "some count: 3");
  assert.equal(detailWords("constructor", null), "");
  assert.equal(detailWords("account.disable", { removed: true }), "details removed with the account");
  assert.deepEqual(who(line({ actor_email: "device:" + id, actor_name: "DESKTOP" })), { text: "Computer DESKTOP", filter: { person: "device:" + id } });
  assert.equal(who(line({ actor_email: "device:admin@example.org" })).note, "from a computer");
  assert.equal(who(line({ actor_email: "deleted:" + id })).text, "a deleted account");
  assert.deepEqual(about(line({ target_name: "Kari", target_account_id: id, target_account_name: "Kari" })), { text: "Kari", note: undefined, filter: { account: id } });
  assert.deepEqual(about(line({ target_name: "laptop", target_account_id: id, target_account_name: "Kari" })).note, "Kari");
  assert.equal(about(line({})).text, "No longer exists …9G5FAV");
  assert.equal(about(line({ action: "key.self_register" })).text, "Encryption key …9G5FAV");
  assert.equal(about(line({ target: null })).text, "");
});

// H2: one list of earlier versions, and what "Bring this version back" takes of each layer
const sn = (id, at, device) => ({ id, created_at: at, device_id: device, device_name: device });
t("versions: parts saved within a minute by one computer are one version; others are their own", () => {
  const l = {
    common: { items: [sn("c3", 500_000, "a"), sn("c2", 300_000, "b"), sn("c1", 100_000, "a")], more: false },
    firefox: { items: [sn("f2", 490_000, "a"), sn("f1", 299_000, "a")], more: false },
  };
  const r = versions(l);
  assert.deepEqual(r.list.map((v) => v.parts.map((p) => p.s.id)), [["c3", "f2"], ["c2"], ["f1"], ["c1"]]);
  assert.equal(r.more, false);
});
t("versions: layers saved at different times; the older layer's newest version goes back with it", () => {
  const l = {
    common: { items: [sn("c2", 500_000, "a"), sn("c1", 100_000, "a")], more: false },
    firefox: { items: [sn("f1", 200_000, "a")], more: false },
  };
  assert.deepEqual(partsAt(l, 500_000).parts.map((p) => p.s.id), ["c2", "f1"]);
  // before firefox had anything: it stays as it is
  assert.deepEqual(partsAt(l, 100_000), { parts: [{ layer: "common", s: l.common.items[1] }], kept: ["firefox"] });
});
t("versions: the list stops where a layer's older ones are not loaded", () => {
  const l = {
    common: { items: [sn("c2", 500_000, "a"), sn("c1", 400_000, "a")], more: true },
    firefox: { items: [sn("f1", 100_000, "a")], more: false },
  };
  const r = versions(l);
  assert.deepEqual(r.list.map((v) => v.at), [500_000, 400_000]);
  assert.equal(r.more, true);
  assert.deepEqual(partsAt(l, 300_000).kept, []);
});

t("conflicts are counted by profile, not by computer", () => {
  const dev = (id, a, b) => ({ id, revoked_at: null, variants: [{ profile_id: "p", conflicts: a }, { profile_id: "q", conflicts: b }] });
  assert.equal(conflictTotal({ devices: [dev("1", 3, 0), dev("2", 3, 1)] }), 4);
});

t("an old report of a computer that stopped reporting a profile does not keep its conflicts", () => {
  const dev = (id, at, n, family = "firefox") => ({ id, revoked_at: null, variants: [{ profile_id: "p", family, conflicts: n, reported_at: at }] });
  assert.equal(conflictTotal({ devices: [dev("old", 1000, 7), dev("new", 2000, 0)] }), 0);
  assert.equal(conflictTotal({ devices: [dev("old", 1000, 7, "waterfox"), dev("new", 2000, 0)] }), 7); // nobody newer says anything about that browser
});

t("moments are written in local time, near ones by name, the exact one with its zone", () => {
  const now = new Date(2026, 11, 27, 14, 40).getTime();
  const at = (d, h, m) => new Date(2026, 11, d, h, m, 5).getTime();
  assert.equal(localTime(at(27, 14, 26), now), "today at 14:26");
  assert.equal(localTime(at(28, 14, 28), now), "tomorrow at 14:28");
  assert.equal(localTime(at(26, 9, 0), now), "yesterday at 09:00");
  assert.equal(localTime(at(30, 0, 5), now), "30 Dec 2026, 00:05");
  assert.equal(localTime(null, now), "never");
  assert.equal(localDate(at(3, 1, 0)), "3 Dec 2026");
  assert.match(exactTime(at(27, 14, 26)), /^27 Dec 2026, 14:26:05 UTC[+-]\d\d:\d\d$/);
});

console.log(`${n} unit tests passed`);
