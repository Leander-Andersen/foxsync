// The administrator's page shows words, not codes: every value a computer may report has them.
import { describe, expect, it } from "vitest";
import { adviceWords, codeWords, kindWords, stepWords, systemWords, tookWords } from "../../../ui/src/diagWords";
import { CODES, KINDS, OSES, STEPS } from "../../src/diag/fields";

describe("diagnostics words", () => {
  it.each([
    ["step", STEPS, stepWords],
    ["code", CODES, codeWords],
    ["kind", KINDS, kindWords],
    ["system", OSES, systemWords],
  ] as const)("has words for every %s", (_, list, words) => {
    // "bookmarks" for "bookmark" counts; the code itself does not
    expect(list.filter((v) => words(v) === v)).toEqual([]);
  });
  it("has something to do for every code", () => {
    expect(CODES.filter((c) => c !== "other" && adviceWords(c) === adviceWords("other"))).toEqual([]);
  });
  it("says how long it took", () => {
    expect([400, 12_300, 180_000].map(tookWords)).toEqual(["400 ms", "12.3 s", "3 min"]);
  });
});
