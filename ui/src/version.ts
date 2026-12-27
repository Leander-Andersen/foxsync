/** The same ordering as compareVersions of worker/src/target.ts: a test build is older than its release. */
export function compareVersions(a: string, b: string): number {
  const parse = (v: string) => {
    const i = v.indexOf("-");
    return { n: (i < 0 ? v : v.slice(0, i)).split(".").map(Number), pre: i < 0 ? "" : v.slice(i + 1) };
  };
  const x = parse(a);
  const y = parse(b);
  for (let i = 0; i < 3; i++) if ((x.n[i] ?? 0) !== (y.n[i] ?? 0)) return (x.n[i] ?? 0) < (y.n[i] ?? 0) ? -1 : 1;
  if (x.pre === y.pre) return 0;
  if (x.pre === "") return 1;
  if (y.pre === "") return -1;
  return x.pre.localeCompare(y.pre, "en", { numeric: true }) < 0 ? -1 : 1;
}
