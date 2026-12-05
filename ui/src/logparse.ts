/** One line of the background sync log (ts=... level=... msg="..." key="value" ...) as table cells. */
export interface LogRow {
  raw: string;
  /** unix ms, null when the line has no readable timestamp */
  at: number | null;
  level: "info" | "warn" | "error";
  /** the logical profile id the line is about, when it names one */
  profile: string | null;
  /** firefox / waterfox when the line names a browser */
  family: string | null;
  msg: string;
  /** the rest of the key=value pairs worth showing (errors, retry delay) */
  detail: string;
  /** short outcome for the Result column */
  result: string;
  /** what the result means, for the tooltip */
  tip: string;
  problem: boolean;
}

const PAIR = /([A-Za-z_][\w.-]*)=("(?:[^"\\]|\\.)*"|\S*)/g;

function unquote(v: string): string {
  if (v.startsWith('"') && v.endsWith('"') && v.length >= 2) {
    try {
      return JSON.parse(v) as string;
    } catch {
      return v.slice(1, -1);
    }
  }
  return v;
}

export function parseLogLine(raw: string): LogRow {
  const kv = new Map<string, string>();
  for (const m of raw.matchAll(PAIR)) kv.set(m[1]!, unquote(m[2]!));
  const ts = kv.get("ts");
  const at = ts && !Number.isNaN(Date.parse(ts)) ? Date.parse(ts) : null;
  const lv = kv.get("level");
  const structured = at !== null && kv.has("msg");
  const level: LogRow["level"] = lv === "error" ? "error" : lv === "warn" ? "warn" : "info";
  const msg = structured ? kv.get("msg")! : raw;
  const err = kv.get("err");
  const retry = kv.get("retry_in");
  const detail = [err ? `Reason: ${err}` : "", retry ? `retrying in ${retry}` : ""].filter(Boolean).join("; ");
  let result = "OK";
  let tip = "Done, nothing to do.";
  if (level === "error") {
    result = "Error";
    tip = "Something failed and needs you. The message says what.";
  } else if (level === "warn" && retry) {
    result = "Failed: retrying";
    tip = "This step failed. foxsync tries again by itself after the delay shown in the message.";
  } else if (level === "warn") {
    result = "Needs a look";
    tip = "Not an outage, but something is skipped or waiting. The message says what.";
  }
  return {
    raw,
    at,
    level,
    profile: kv.get("profile") ?? null,
    family: kv.get("family") ?? kv.get("linked_as") ?? null,
    msg,
    detail,
    result,
    tip,
    problem: level !== "info",
  };
}

/** Newest first, as the table shows it. */
export function parseLog(lines: string[]): LogRow[] {
  return lines.filter((l) => l.trim() !== "").map(parseLogLine).reverse();
}
