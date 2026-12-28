// The administrator's page shows words, not codes: every value a computer may report has them.
import { describe, expect, it } from "vitest";
import { DETAILED_ADDS, adviceWords, codeWords, countedWords, detailStepWords, kindWords, layerWords, resultWords, stepFacts, stepWords, systemWords, tookWords, whyWords } from "../../../ui/src/diagWords";
import { CODES, DETAIL_STEPS, KIND_COUNTS, KINDS, LAYERS, OSES, RESULTS, STEPS, WHY } from "../../src/diag/fields";

describe("diagnostics words", () => {
  it.each([
    ["step", STEPS, stepWords],
    ["code", CODES, codeWords],
    ["kind", KINDS, kindWords],
    ["system", OSES, systemWords],
    ["detailed step", DETAIL_STEPS, detailStepWords],
    ["result", RESULTS, resultWords],
    ["counted kind", KIND_COUNTS.filter((k) => k !== "bookmarks" && k !== "settings"), countedWords],
    ["reason", WHY, whyWords],
    ["layer", LAYERS, layerWords],
  ] as const)("has words for every %s", (_, list, words) => {
    // "bookmarks" for "bookmark" counts; the code itself does not
    expect(list.filter((v) => words(v) === v)).toEqual([]);
  });
  it("says that an upload sent nothing of what was found", () => {
    const step = { step: "upload", uploaded: { settings: 3 } } as unknown as Parameters<typeof stepFacts>[0];
    expect(stepFacts(step, { bookmarks: 200, settings: 3 })).toContain("uploaded 0 bookmarks, 3 settings");
    expect(stepFacts({ ...step, uploaded: {} }, undefined)).toContain("uploaded nothing");
    expect(DETAILED_ADDS).toContain("7 days");
  });
  it("has something to do for every code", () => {
    expect(CODES.filter((c) => c !== "other" && adviceWords(c) === adviceWords("other"))).toEqual([]);
  });
  it("says how long it took", () => {
    expect([400, 12_300, 180_000].map(tookWords)).toEqual(["400 ms", "12.3 s", "3 min"]);
  });
});
