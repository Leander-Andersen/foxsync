import { bytes } from "../../format";

export interface Seg {
  key: string;
  label: string;
  bytes: number;
  /** a --c value of styles.css: now, older, free-up, other, room, 1..5 */
  color: string;
}

/**
 * One bar in coloured parts with its legend, like the storage page of a phone. A part that is there is always visible
 * (a few pixels at least); the numbers beside the dots are the true ones. `small`: the bar alone, for a row of a list.
 */
export function StorageBar({ segs, title, small, scale, fmt = bytes, nothing = "nothing stored" }: { segs: Seg[]; title: string; small?: boolean; /** bytes of a full bar; default: the sum */ scale?: number; /** how a size is written (the costs bars hold money) */ fmt?: (n: number) => string; nothing?: string }) {
  const shown = segs.filter((s) => s.bytes > 0);
  const sum = shown.reduce((n, s) => n + s.bytes, 0);
  const rest = Math.max(0, (scale ?? sum) - sum);
  const said = `${title}: ${shown.map((s) => `${s.label} ${fmt(s.bytes)}`).join(", ") || nothing}`;
  return (
    <div class={"storage" + (small ? " small-bar" : "")}>
      <div class="sbar" role="img" aria-label={said} data-testid="sbar">
        {shown.map((s) => (
          <span key={s.key} class={"seg c-" + s.color} style={{ flexGrow: s.bytes / (sum || 1) }} title={`${s.label}: ${fmt(s.bytes)}`} />
        ))}
        {rest > 0 && <span class="rest" style={{ flexGrow: rest / (sum || 1) }} />}
      </div>
      {!small && (
        <ul class="slegend" data-testid="slegend">
          {segs.filter((s) => s.bytes > 0 || s.key === "now").map((s) => (
            <li key={s.key} data-seg={s.key}>
              <span class={"dot c-" + s.color} aria-hidden="true" />
              <span>{s.label}</span> <strong>{fmt(s.bytes)}</strong>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
