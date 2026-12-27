// The reader of user lists (src/csv.ts) on the made-up files in tests/csv/. Run: node --experimental-strip-types tests/csv.mjs
import assert from "node:assert/strict";
import fs from "node:fs";
import { CsvError, GROUPS, MAX_BYTES, findColumns, groupOf, guestAddress, readPeople, readTable } from "../src/csv.ts";

let n = 0;
const t = (name, fn) => (fn(), n++, console.log("  ok: " + name));
const file = (name) => new Uint8Array(fs.readFileSync(new URL("./csv/" + name, import.meta.url)));
const read = (name, use = "both") => {
  const table = readTable(file(name));
  const found = findColumns(table.headers);
  return { table, ...found, ...readPeople(table, found.columns, use) };
};
const bytes = (s) => new TextEncoder().encode(s);

t("the Entra export: guests, disabled, doubles, no address, two addresses", () => {
  const r = read("entra.csv");
  assert.equal(r.table.encoding, "UTF-8");
  assert.equal(r.table.separator, ",");
  assert.equal(r.ask, false);
  assert.equal(r.differing, 1);
  const [kari, ola, per, nina, gone, again, room] = r.entries;
  assert.deepEqual([kari.email, kari.alias, kari.name, kari.line], ["kari@example.org", null, "Kari Example", 2]);
  assert.deepEqual([ola.email, ola.alias], ["ola.example@example.org", "ola@tenant.example.org"]);
  assert.deepEqual([per.email, per.guest, per.check], ["per@example.com", true, false]);
  // no mail: worked out from the login name, and to be checked by a person
  assert.deepEqual([nina.email, nina.guest, nina.check], ["nina_van_dyk@example.net", true, true]);
  assert.ok(!r.entries.some((e) => e.email?.includes("#ext#")));
  assert.equal(gone.disabled, true);
  assert.equal(again.twice, true);
  assert.deepEqual([room.email, room.label, room.line], [null, "Meeting room 3", 8]);
  const says = (result) => ({ email: "", result });
  const groups = r.entries.map((e) => groupOf(e, says(e === ola ? "has_account" : "added")));
  assert.deepEqual(groups, ["invite", "account", "guests", "guests", "disabled", "twice", "noaddress"]);
  assert.equal(groupOf(kari, says("approved")), "asked");
  assert.equal(groupOf(kari, says("exists")), "invited");
  assert.equal(groupOf(kari, says("conflict")), "conflict");
});

t("which of two addresses", () => {
  const ola = (use) => read("entra.csv", use).entries[1];
  assert.deepEqual([ola("mail").email, ola("mail").alias], ["ola.example@example.org", null]);
  assert.deepEqual([ola("login").email, ola("login").alias], ["ola@tenant.example.org", null]);
});

t("a guest's address comes from the last _ before #EXT#", () => {
  assert.equal(guestAddress("per_example.com#EXT#@tenant.onmicrosoft.com"), "per@example.com");
  assert.equal(guestAddress("first_last_example.net#ext#@t.onmicrosoft.com"), "first_last@example.net");
  assert.equal(guestAddress("nounderscore#EXT#@t.onmicrosoft.com"), null);
});

t("admin center, semicolons, sep=, tabs", () => {
  const a = read("admincenter.csv");
  assert.deepEqual(a.entries.map((e) => [e.email, e.disabled]), [["bo@example.org", false], ["blocked@example.org", true]]);
  const s = read("semicolon.csv");
  assert.equal(s.table.separator, ";");
  assert.deepEqual(s.entries.map((e) => e.name), ["Åse Ødegård", "Bjørn Æsen"]);
  const p = read("sep.csv");
  assert.deepEqual([p.table.separator, p.entries.length, p.entries[0].name], [";", 1, "Sep, Example"]);
  const tab = read("tab.csv");
  assert.deepEqual([tab.table.separator, tab.entries[0].name], ["\t", "Tab Example"]);
});

t("UTF-8 with a mark, UTF-16 both ways and without a mark, Windows-1252", () => {
  assert.deepEqual([read("utf8-bom.csv").entries[0].name, read("utf8-bom.csv").table.headers[0]], ["Bøm Åse", "mail"]);
  for (const f of ["utf16le.csv", "utf16be.csv", "utf16le-nobom.csv"]) {
    const r = read(f);
    assert.deepEqual([r.table.encoding, r.entries[0].email, r.entries[0].name], ["UTF-16", "wide@example.org", "Øystein Wåge"], f);
  }
  const w = read("windows1252.csv");
  assert.deepEqual([w.table.encoding, w.entries[0].name], ["Windows-1252", "Jørgen Blåbærsyltetøy"]);
});

t("quotes and line breaks in fields, empty lines", () => {
  const r = read("quotes.csv");
  assert.deepEqual(r.entries.map((e) => e.name), ['Example, Quoted "Q"', "Two lines", "After"]);
});

t("templates with a version row, group members, member type", () => {
  const tpl = read("template.csv");
  assert.deepEqual([tpl.entries[0].email, tpl.entries[0].name], ["tpl@example.org", "Template Example"]);
  assert.equal(read("group-members.csv").entries[0].email, "member@example.org");
  assert.deepEqual(read("membertype.csv").entries.map((e) => e.notPerson), [false, true]);
});

t("missing or doubled columns are asked about, a plain list needs none", () => {
  const none = read("no-columns.csv");
  assert.equal(none.ask, true);
  assert.equal(none.columns.email, null);
  const picked = readPeople(none.table, { ...none.columns, email: 0 }, "both");
  assert.deepEqual(picked.entries.map((e) => e.email), ["mystery@example.org", "other@example.org"]);
  const two = read("two-email-columns.csv");
  assert.deepEqual([two.ask, two.columns.email], [true, null]);
  const plain = readTable(file("plain-list.csv"));
  assert.deepEqual([plain.headers, plain.rows.length], [["Column 1"], 3]);
});

t("formulas, HTML, long and reversed names are plain text", () => {
  const r = read("hostile.csv");
  assert.equal(r.entries[0].name, '=HYPERLINK("http://example.org")');
  assert.equal(r.entries[1].name, "<img src=x onerror=alert(1)>");
  assert.equal(r.entries[2].name.length, 64);
  assert.equal(r.entries[3].name, "abc gpj.exe");
  // a legal if odd address stays text; the server applies the same rule
  assert.equal(r.entries[4].email, null);
});

t("files that cannot be used say why", () => {
  const why = (b) => {
    try {
      readTable(b);
    } catch (e) {
      assert.ok(e instanceof CsvError && e.message.length > 20, String(e));
      return e.problem;
    }
    return "read";
  };
  assert.equal(why(file("empty.csv")), "empty");
  assert.equal(why(file("header-only.csv")), "empty");
  assert.equal(why(file("open-quote.csv")), "open_quote");
  assert.equal(why(file("picture.csv")), "not_text");
  assert.equal(why(file("workbook.csv")), "excel");
  assert.equal(why(new Uint8Array(MAX_BYTES + 1)), "too_large");
  assert.equal(why(bytes("mail\n" + "a@example.org\n".repeat(10_001))), "too_many_rows");
});

t("10,000 rows", () => {
  const big = bytes("mail;displayName\n" + Array.from({ length: 10_000 }, (_, i) => `u${i}@example.org;User ${i}`).join("\n"));
  const at = Date.now();
  const table = readTable(big);
  const { entries } = readPeople(table, findColumns(table.headers).columns, "both");
  assert.equal(entries.length, 10_000);
  assert.ok(entries.every((e) => e.email && !e.twice));
  assert.ok(Date.now() - at < 3000);
});

const rows = (text, use = "both") => {
  const table = readTable(bytes(text));
  return readPeople(table, findColumns(table.headers).columns, use).entries;
};
const added = { email: "", result: "added" };

t("one person's login name that is another's mail address: neither row is invited", () => {
  const text = "displayName,mail,userPrincipalName\nAnna,anna@example.org,kari@example.org\nKari,kari@example.org,kari2@example.org\n";
  // whichever address is used: the other one is still theirs
  for (const use of ["both", "mail", "login"]) {
    const r = rows(text, use);
    assert.deepEqual(r.map((e) => groupOf(e, added)), ["shared", "shared"], use);
    assert.deepEqual(r.map((e) => e.shared), [{ address: "kari@example.org", line: 3 }, { address: "kari@example.org", line: 2 }]);
  }
});

t("a shared address under two names: neither; the same person twice: once", () => {
  assert.deepEqual(rows("mail,userPrincipalName,displayName\ninfo@example.org,ola@example.org,Ola\ninfo@example.org,kari@example.org,Kari\n").map((e) => groupOf(e, added)), ["shared", "shared"]);
  assert.deepEqual(rows("mail,displayName\na@example.org,Ola\na@example.org,ola\nb@example.org,\nb@example.org,Bo\n").map((e) => groupOf(e, added)), ["invite", "twice", "invite", "twice"]);
  assert.deepEqual(rows("mail,userPrincipalName,displayName\na@example.org,,Ola\na@example.org,o@example.org,Ola\n").map((e) => groupOf(e, added)), ["twice", "invite"]);
});

t("a disabled row or a guest does not swallow the row that can be invited", () => {
  assert.deepEqual(rows("mail,accountEnabled\na@example.org,False\na@example.org,True\n").map((e) => groupOf(e, added)), ["twice", "invite"]);
});

t("somebody refused before is not ticked", () => {
  const g = groupOf(rows("mail\na@example.org\n")[0], { email: "a@example.org", result: "denied" });
  assert.equal(g, "refused");
  assert.equal(GROUPS.find((x) => x.id === g).ticked, false);
});

t("an address without a proper domain is not one", () => {
  assert.deepEqual(rows("mail\nola@firm\na..b@example.org\nok@example.org\n").map((e) => e.email), [null, null, "ok@example.org"]);
});

console.log(`${n} CSV tests passed`);
