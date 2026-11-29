// Small line diff (Myers O(ND), after trimming the common head and tail). No dependencies; this
// file must not import anything (tests/unit.mjs loads it directly with node).

export type Op = "eq" | "del" | "add";
export interface DiffLine {
  op: Op;
  text: string;
  /** 1-based line numbers in a and b (0 when the line is not on that side) */
  a: number;
  b: number;
}

export function splitLines(s: string): string[] {
  if (s === "") return [];
  const l = s.split(/\r\n|\n|\r/);
  if (l[l.length - 1] === "") l.pop(); // trailing newline is not an extra empty line
  return l;
}

const MAX_D = 1500; // beyond this many edits the middle is shown as one block of changes

/** Line diff of a (op "del" = only in a) against b (op "add" = only in b). */
export function diffLines(a: string[], b: string[]): DiffLine[] {
  let head = 0;
  while (head < a.length && head < b.length && a[head] === b[head]) head++;
  let tail = 0;
  while (tail < a.length - head && tail < b.length - head && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++;
  const am = a.slice(head, a.length - tail);
  const bm = b.slice(head, b.length - tail);
  const out: DiffLine[] = [];
  for (let i = 0; i < head; i++) out.push({ op: "eq", text: a[i]!, a: i + 1, b: i + 1 });
  for (const e of myers(am, bm)) {
    out.push(e);
  }
  // number the middle part
  let ai = head, bi = head;
  for (let k = head; k < out.length; k++) {
    const l = out[k]!;
    if (l.op !== "add") ai++;
    if (l.op !== "del") bi++;
    l.a = l.op === "add" ? 0 : ai;
    l.b = l.op === "del" ? 0 : bi;
  }
  for (let i = 0; i < tail; i++) out.push({ op: "eq", text: a[a.length - tail + i]!, a: a.length - tail + i + 1, b: b.length - tail + i + 1 });
  return out;
}

function myers(a: string[], b: string[]): DiffLine[] {
  const n = a.length, m = b.length;
  if (n === 0) return b.map((t) => ({ op: "add", text: t, a: 0, b: 0 }));
  if (m === 0) return a.map((t) => ({ op: "del", text: t, a: 0, b: 0 }));
  const max = Math.min(n + m, MAX_D);
  const off = max + 1;
  let v = new Int32Array(2 * max + 3);
  const trace: Int32Array[] = [];
  let found = -1;
  for (let d = 0; d <= max && found < 0; d++) {
    trace.push(v.slice());
    for (let k = -d; k <= d; k += 2) {
      let x: number;
      if (k === -d || (k !== d && v[off + k - 1]! < v[off + k + 1]!)) x = v[off + k + 1]!;
      else x = v[off + k - 1]! + 1;
      let y = x - k;
      while (x < n && y < m && a[x] === b[y]) (x++, y++);
      v[off + k] = x;
      if (x >= n && y >= m) {
        found = d;
        break;
      }
    }
  }
  if (found < 0) {
    return [...a.map((t) => ({ op: "del" as Op, text: t, a: 0, b: 0 })), ...b.map((t) => ({ op: "add" as Op, text: t, a: 0, b: 0 }))];
  }
  // backtrack
  const rev: DiffLine[] = [];
  let x = n, y = m;
  for (let d = found; d > 0; d--) {
    const pv = trace[d]!; // v as it was before step d
    const k = x - y;
    const down = k === -d || (k !== d && pv[off + k - 1]! < pv[off + k + 1]!); // came from k+1: an insertion
    const prevK = down ? k + 1 : k - 1;
    const px = pv[off + prevK]!;
    const py = px - prevK;
    const sx = down ? px : px + 1; // where the snake (diagonal run of equal lines) starts
    while (x > sx) {
      rev.push({ op: "eq", text: a[x - 1]!, a: 0, b: 0 });
      x--;
      y--;
    }
    if (down) rev.push({ op: "add", text: b[y - 1]!, a: 0, b: 0 });
    else rev.push({ op: "del", text: a[x - 1]!, a: 0, b: 0 });
    x = px;
    y = py;
  }
  while (x > 0 && y > 0) {
    rev.push({ op: "eq", text: a[x - 1]!, a: 0, b: 0 });
    x--;
    y--;
  }
  return rev.reverse();
}

export interface Hunk {
  /** lines of a hunk, with up to `context` unchanged lines around the changes */
  lines: DiffLine[];
}

/** Collapses long unchanged runs: hunks of changes with `context` lines around them. */
export function hunks(d: DiffLine[], context = 3): Hunk[] {
  const keep = new Array<boolean>(d.length).fill(false);
  d.forEach((l, i) => {
    if (l.op === "eq") return;
    for (let j = Math.max(0, i - context); j <= Math.min(d.length - 1, i + context); j++) keep[j] = true;
  });
  const out: Hunk[] = [];
  let cur: DiffLine[] | null = null;
  d.forEach((l, i) => {
    if (keep[i]) (cur ??= []).push(l);
    else if (cur) (out.push({ lines: cur }), (cur = null));
  });
  if (cur) out.push({ lines: cur });
  return out;
}
