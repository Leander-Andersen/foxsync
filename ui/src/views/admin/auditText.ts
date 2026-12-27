// A line of the audit log in words. Pure: no page, no server (tests/unit.mjs).
import { quotaBytes } from "../../errors.ts";
import type { AuditEntry } from "../../adminapi/audit";

const ID = /^[0-9A-HJKMNP-TV-Z]{26}$|^[0-9a-f]{32,}$/;
const short = (id: string) => "…" + id.slice(-6);

const count = (n: unknown, one: string, many: string) => (typeof n === "number" ? `${n} ${n === 1 ? one : many}` : "");
const str = (v: unknown) => (typeof v === "string" ? v : "");
const change = (from: unknown, to: unknown, none: string) => `${str(from) || none} → ${str(to) || none}`;
const limit = (v: unknown) => (typeof v === "number" ? quotaBytes(v) : "default");

type D = Record<string, unknown>;
const WORDS: Record<string, (d: D) => (string | false)[]> = {
  "account.update_channel": (d) => [change(d.from, d.to, "server default")],
  "account.quota": (d) => [`${limit(d.previous)} → ${limit(d.quota_bytes)}`],
  "account.merge": (d) => [count(d.identities, "address", "addresses"), count(d.devices, "computer", "computers"), count(d.profiles, "profile", "profiles") + " moved"],
  "account.rename": (d) => [str(d.name) && `now “${str(d.name)}”`],
  "identity.attach": (d) => [str(d.email)],
  "access_list.connect": (d) => [typeof d.list === "string" && d.list, d.created === true && "new list"],
  "access_list.change": (d) => [typeof d.list === "string" && d.list, typeof d.from === "string" && `was ${d.from}`],
  "access_list.disconnect": (d) => [typeof d.list === "string" && d.list],
  "access_list.forget": (d) => [typeof d.list === "string" && d.list, typeof d.addresses === "number" && count(d.addresses, "address", "addresses")],
  "access_list.add": (d) => [Array.isArray(d.addresses) && count(d.addresses.length, "address", "addresses")],
  "access_list.remove": (d) => [Array.isArray(d.addresses) && count(d.addresses.length, "address", "addresses")],
  "identity.detach": (d) => [str(d.email)],
  "signup.approve": (d) => [d.new_account ? "as a new account" : "into an existing account", d.was_denied === true && "had been refused"],
  "device.revoke": (d) => [d.by_admin === true && "by an administrator"],
  "device.block": (d) => [typeof d.with === "string" && "together with another computer"],
  "device.unblock": () => [],
  "enrollment.blocked": () => [],
  "account.sync_settings": (d) => [
    typeof d.push_every_min === "number" && `upload every ${d.push_every_min} min`,
    typeof d.poll_every_min === "number" && `check every ${d.poll_every_min} min`,
    d.paused === true && "paused",
    typeof d.auto_update === "boolean" && `automatic updates ${d.auto_update ? "on" : "off"}`,
  ],
  "update_channel.set": (d) => [change(d.from, d.to, "main")],
  "profile.rename": (d) => [str(d.name) ? change(d.previous_name, d.name, "?") : "name removed"],
  "profile.delete": (d) => [str(d.name) && `“${str(d.name)}”`],
  "profile.undelete": (d) => [str(d.name) && `“${str(d.name)}”`],
  "profile.purge": (d) => [str(d.name) && `“${str(d.name)}”`],
  "profile.set_head": (d) => [str(d.layer) && `${str(d.layer)} layer`],
  "retention.update": () => ["rules or limits saved"],
  "backup.cancel": (d) => [str(d.name) && `of “${str(d.name)}”`],
  "backup.group.create": () => [],
  "backup.group.update": (d) => [count(d.accounts, "account", "accounts") + " affected", d.deletes_more === true && "deletes more"],
  "backup.group.delete": (d) => [count(d.accounts, "account", "accounts") + " affected", d.deletes_more === true && "deletes more"],
  "backup.group.members": (d) => [count(d.accounts, "account", "accounts") + " affected", d.deletes_more === true && "deletes more"],
  "retention.cleanup": (d) => [count(d.snapshots_removed, "old version removed", "old versions removed"), typeof d.bytes_before === "number" && typeof d.bytes_after === "number" && `${quotaBytes(d.bytes_before)} → ${quotaBytes(d.bytes_after)}`],
  "account.start_over": (d) => [count(d.profiles, "profile removed", "profiles removed"), count(d.keys, "old key", "old keys")],
  "key.verifier_reset": (d) => [d.forced === true && "forced"],
  "enrollment.approve": () => [],
  "enrollment.deny": () => [],
  "enrollment.bad_code": () => [],
  "key.self_register": () => [],
  "key.self_denied": () => [],
  "key.verifier_accept": () => [],
  "key.verifier_promoted": () => [],
};

/** The detail as a few words; "" when there is nothing worth saying. Unknown actions: their plain values, without ids. */
export function detailWords(action: string, detail: unknown): string {
  if (typeof detail !== "object" || detail === null || Array.isArray(detail)) return "";
  const d = detail as D;
  if (d.removed === true) return "details removed with the account";
  const words = Object.hasOwn(WORDS, action)
    ? WORDS[action]!(d)
    : Object.entries(d)
        .filter(([, v]) => (typeof v === "string" && !ID.test(v)) || typeof v === "number" || typeof v === "boolean")
        .slice(0, 4)
        .map(([k, v]) => `${k.replace(/_/g, " ")}: ${String(v)}`);
  return words.filter(Boolean).join(", ");
}

/** Somebody or something in a line, as it is read; `filter` is what a click on it narrows the log to. */
export interface Named {
  text: string;
  /** an address: shown so that it can wrap */
  email?: boolean;
  note?: string;
  filter?: { person?: string; account?: string };
}

export function who(e: AuditEntry): Named {
  const a = e.actor_email ?? "";
  if (a.startsWith("deleted:")) return { text: "a deleted account" };
  if (a.startsWith("device:")) {
    const rest = a.slice(7);
    if (rest.startsWith("deleted:")) return { text: "a computer of a deleted account" };
    if (rest.includes("@")) return { text: rest, email: true, note: "from a computer", filter: { person: rest } };
    return { text: e.actor_name ? `Computer ${e.actor_name}` : `A removed computer ${short(rest)}`, filter: { person: a } };
  }
  if (a.includes("@")) return { text: a, email: true, filter: { person: a } };
  return { text: a || "the server" };
}

export function about(e: AuditEntry): Named {
  const t = e.target;
  if (!t) return { text: "" };
  if (t.startsWith("deleted:")) return { text: "a deleted account" };
  const account = e.target_account_id ? { account: e.target_account_id } : undefined;
  if (t.includes("@")) return { text: t, email: true, note: e.target_account_name ?? undefined, filter: account ?? { person: t } };
  if (e.target_name) {
    const owner = e.target_account_name && e.target_account_name !== e.target_name ? e.target_account_name : undefined;
    return { text: e.target_name, note: owner, filter: account };
  }
  if (e.action.startsWith("key.")) return { text: `Encryption key ${short(t)}` };
  if (ID.test(t)) return { text: `No longer exists ${short(t)}` };
  return { text: t };
}
