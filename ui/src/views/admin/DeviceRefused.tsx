// Who was turned away by a block, found by the code the person reads out, and the way to let that one computer in
// (DESIGN section 99).
import { useState } from "preact/hooks";
import type { Refusal } from "../../adminapi/devices";
import { absTime } from "../../format";
import { ListFoot, SearchBox, useList } from "../../list";
import { remote, setQuery, toast, useRoute } from "../../store";
import { Banner, Dialog, ErrorBox, HoldButton, Loading, PageHead, Pill, useAction } from "../../ui";

const PAGE = 50;
const KINDS: Record<string, string> = { board: "mainboard", nic: "network card", disk: "disk" };
export const SECOND_HAND = "Only the mainboard and one network card match: it may be a second-hand mainboard.";

/** "3 of 4 parts: mainboard, 2 network cards" */
const matchedText = (r: Refusal) =>
  `${r.shared} of ${r.of} parts: ${[...new Set(r.matched)]
    .map((k) => {
      const n = r.matched.filter((x) => x === k).length;
      return n > 1 ? `${n} ${KINDS[k] ?? k}s` : (KINDS[k] ?? k);
    })
    .join(", ")}`;

function AllowDialog({ r, onClose, onDone }: { r: Refusal; onClose: () => void; onDone: () => void }) {
  const a = useAction();
  const [round, setRound] = useState(0);
  return (
    <Dialog
      title={`Let "${r.name}" in?`}
      onClose={() => !a.busy && onClose()}
      footer={
        <>
          <button class="btn" onClick={onClose} disabled={a.busy}>
            Cancel
          </button>
          <HoldButton
            key={round}
            label="Hold to let in"
            busyLabel="Letting in…"
            onDone={async () => {
              const ok = await a.run(async () => {
                await remote().admin.allowRefused(r.id);
                return true;
              });
              if (!ok) return setRound((n) => n + 1);
              toast(`${r.name} can be connected now. The person connects it again and approves it.`);
              onDone();
              onClose();
            }}
          />
        </>
      }
    >
      <div class="stack">
        <p>This one computer can then be connected, although it matches a block. The block stays for every other computer. It is written in the audit log.</p>
        {r.board_only && <p>{SECOND_HAND}</p>}
        {r.shared === r.of && (
          <Banner level="warn" title="Every part of the blocked computer matched">
            This looks like the blocked computer itself. Let it in only if you know that it is not, or that it may connect again.
          </Banner>
        )}
        {a.error && <ErrorBox error={a.error} what="Could not let it in" />}
      </div>
    </Dialog>
  );
}

export function DeviceRefused() {
  const { query } = useRoute();
  const q = query.get("q") ?? "";
  const list = useList<{ q: string }, Refusal>((p, cursor) => remote().admin.refusals({ q: p.q.trim(), limit: PAGE, cursor }), { q });
  const [allow, setAllow] = useState<Refusal | null>(null);
  const rows = list.rows;
  return (
    <>
      <PageHead title="Refused computers" sub="Turned away by a block in the last 90 days." crumbs={[{ label: "Computers", href: "#/admin/devices" }, { label: "Refused" }]} />
      <div class="filters">
        <SearchBox label="Search code, computer, name or email address" value={q} onInput={(q) => setQuery({ q })} />
      </div>
      {list.error && <ErrorBox error={list.error} retry={list.reload} />}
      {rows === null && !list.error && <Loading />}
      {rows?.length === 0 && <p class="muted">{q ? "Nothing matches." : "No computer has been turned away."}</p>}
      {!!rows?.length && (
        <div class="card scroll-x">
          <table class="t stackable" aria-label="Refused computers">
            <thead>
              <tr>
                <th>When</th>
                <th>Code</th>
                <th>Computer</th>
                <th>Person</th>
                <th>Refused by the block of</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id}>
                  <td data-label="When">{absTime(r.at)}</td>
                  <td data-label="Code">
                    <span class="mono nowrap">{r.code}</span>
                  </td>
                  <td data-label="Computer">
                    <strong class="wrapany">{r.name}</strong>
                  </td>
                  <td data-label="Person">
                    <span class="wrapany">{r.account.name || r.account.emails[0] || "no account"}</span>
                  </td>
                  <td data-label="Refused by the block of">
                    {r.block.name === null ? (
                      "a computer of a deleted account"
                    ) : (
                      <a class="wrapany" href={`#/admin/devices/${r.block.id}`}>
                        {r.block.name}
                      </a>
                    )}
                    <div class="muted small">{matchedText(r)}</div>
                    {r.board_only && <div class="muted small">{SECOND_HAND}</div>}
                  </td>
                  <td>
                    {r.allowed_at ? (
                      <Pill level="ok">Let in</Pill>
                    ) : (
                      <button class="btn sm" aria-label={`Let ${r.name} in`} onClick={() => setAllow(r)}>
                        Let in…
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {!!rows?.length && <ListFoot shown={rows.length} total={list.total} onMore={list.next ? list.more : undefined} busy={list.loading} size={PAGE} />}
      {allow && <AllowDialog r={allow} onClose={() => setAllow(null)} onDone={list.reload} />}
    </>
  );
}
