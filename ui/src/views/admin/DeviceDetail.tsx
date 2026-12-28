import { LinuxOnly } from "../../linuxonly";
import { ComputerProblems } from "../health";
import { useState } from "preact/hooks";
import { familyName, plural } from "../../format";
import { remote, useAsync } from "../../store";
import { Banner, ErrorBox, Loading, PageHead, Time } from "../../ui";
import { SetUpBlocking } from "./SettingsKey";
import { SECOND_HAND } from "./DeviceRefused";
import { BlockDialog, RevokeDialog, StatePill, UnblockDialog, hardwareText, needsKey, partsText, whyNotBlockable } from "./deviceParts";

const HISTORY: Record<string, string> = {
  "enrollment.approve": "Connected",
  "device.revoke": "Removed",
  "device.leave": "Removed by itself",
  "device.block": "Blocked",
  "device.unblock": "Unblocked",
  "device.allow": "A refused computer was let in",
  "device.matches_block": "Seen to have the hardware of a blocked computer",
  "enrollment.blocked": "Turned away",
};

/** One computer as an administrator sees it. */
export function DeviceDetail({ id }: { id: string }) {
  const det = useAsync(() => remote().admin.device(id), [id]);
  const [dialog, setDialog] = useState<"revoke" | "block" | "unblock" | null>(null);
  const d = det.data;
  const crumbs = [{ label: "Computers", href: "#/admin/devices" }, { label: d?.name ?? "Computer" }];
  if (det.error)
    return (
      <>
        <PageHead title="Computer" crumbs={crumbs} />
        <ErrorBox error={det.error} retry={det.reload} />
      </>
    );
  if (!d || d.id !== id) return <Loading />;
  const why = whyNotBlockable(d);
  const close = () => setDialog(null);
  return (
    <>
      <PageHead title={d.name} crumbs={crumbs}>
        <StatePill d={d} />
        {!d.revoked_at && (
          <button class="btn danger" onClick={() => setDialog("revoke")}>
            Remove…
          </button>
        )}
        {d.blocked ? (
          <button class="btn" onClick={() => setDialog("unblock")}>
            Unblock…
          </button>
        ) : (
          <button class="btn danger" disabled={!!why} aria-describedby={why ? "why-not" : undefined} onClick={() => setDialog("block")}>
            Block…
          </button>
        )}
      </PageHead>
      {!d.blocked && why && (
        <Banner level="info" title="This computer cannot be blocked">
          <span id="why-not">
            {why} {d.revoked_at ? "" : "You can remove it now. It can ask to connect again, and someone has to approve that."} {needsKey(d) && <SetUpBlocking />}
          </span>
        </Banner>
      )}
      {d.block && (
        <Banner level="bad" title={d.block.stale ? "Blocked, but this block refuses nobody now" : "Blocked: it cannot be connected again"}>
          By {d.block.by}, <Time ms={d.block.at} exact />.{d.block.reason ? <> Reason: {d.block.reason}</> : null}
          {d.block.stale && <div>This server has not the SETTINGS_KEY the block was made with, so this computer can be connected again.</div>}
          {d.block.let_in > 0 && <div>{plural(d.block.let_in, "computer")} let in although they match.</div>}
          <div>
            <a href="#/admin/devices/refused">Computers that were turned away</a>
          </div>
        </Banner>
      )}
      <section class="block" aria-label="Details">
        <div class="card pad">
          {!d.revoked_at && <ComputerProblems d={d} now={Date.now()} />}
          <dl class="kv">
            <dt>Person</dt>
            <dd>
              {d.account.id ? <a href={`#/admin/accounts/${d.account.id}`}>{d.account.name || "account"}</a> : "none"}
              {d.account.emails.filter((e) => e !== d.account.name).map((e) => (
                <div class="muted small wrapany" key={e}>
                  {e}
                </div>
              ))}
            </dd>
            <dt>Added</dt>
            <dd><Time ms={d.created_at} exact /></dd>
            <dt>Last seen</dt>
            <dd>
              <Time ms={d.last_seen_at} />
            </dd>
            <dt>foxsync version</dt>
            <dd>
              {d.agent_version ?? "not reported"}
              <LinuxOnly v={d.agent_version} />
            </dd>
            <dt>Can be blocked</dt>
            <dd data-testid="device-hardware">
              {d.blocked ? "It is blocked" : why ? "No" : "Yes"}
              <span class="muted small">
                {" "}
                (hardware id: {hardwareText(d)}
                {d.hardware === "known" && `, ${partsText(d.parts)}`})
              </span>
            </dd>
            <dt>Profiles</dt>
            <dd>
              {d.profiles.length === 0 && <span class="muted">none reported</span>}
              {d.profiles.map((p) => (
                <div key={p.name + p.family + p.local_name}>
                  {p.name} <span class="muted small">{familyName(p.family)}, {p.local_name}</span>
                </div>
              ))}
            </dd>
          </dl>
        </div>
      </section>
      <section class="block" aria-label="Same hardware">
        <header>
          <h2>Same hardware</h2>
          <span class="sub">{d.same.length ? plural(d.same.length, "other computer") : "No other computer has any of its parts"}</span>
        </header>
        {d.same.length > 0 && (
          <div class="card scroll-x">
            <table class="t stackable rows" aria-label="Same hardware">
              <thead>
                <tr>
                  <th>Computer</th>
                  <th>Person</th>
                  <th>In common</th>
                  <th>State</th>
                </tr>
              </thead>
              <tbody>
                {d.same.map((s) => (
                  <tr key={s.id} class="clickable">
                    <td data-label="Computer">
                      <a class="stretch wrapany" href={`#/admin/devices/${s.id}`}>
                        <strong>{s.name}</strong>
                      </a>
                    </td>
                    <td data-label="Person">{s.account.name}</td>
                    <td data-label="In common">
                      {s.shared} of {s.of} parts{!s.match && <div class="muted small">possibly the same computer, or a part that moved</div>}
                      {s.board_only && <div class="muted small">{SECOND_HAND}</div>}
                    </td>
                    <td data-label="State">
                      <StatePill d={s} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      {d.audit.length > 0 && (
        <section class="block" aria-label="History">
          <header>
            <h2>History</h2>
          </header>
          <ul class="history">
            {d.audit.map((a, i) => (
              <li key={i}>
                <span class="muted small"><Time ms={a.at} exact /></span> {HISTORY[a.action] ?? a.action}
                {a.actor.includes("@") && <span class="muted small wrapany"> by {a.actor.replace(/^device:/, "")}</span>}
              </li>
            ))}
          </ul>
        </section>
      )}
      {dialog === "revoke" && <RevokeDialog d={d} onClose={close} onDone={det.reload} />}
      {dialog === "block" && <BlockDialog id={d.id} onClose={close} onDone={det.reload} />}
      {dialog === "unblock" && <UnblockDialog d={d} others={d.block_matches} onClose={close} onDone={det.reload} />}
    </>
  );
}
