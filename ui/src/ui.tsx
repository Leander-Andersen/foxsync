import type { ComponentChildren } from "preact";
import { useEffect, useRef, useState, useLayoutEffect } from "preact/hooks";
import { clockSec, exactTime, familyName, localDate, localTime, relTime } from "./format";
import type { Health } from "./derive";
import { dismissToast, useNow, useToasts } from "./store";

// ---- icons (inline, 24px grid, currentColor) ----
const P = (d: string) => (props: { class?: string }) => (
  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" {...props}>
    <path d={d} />
  </svg>
);
export const IconHome = P("M3 11l9-8 9 8M5 10v10h5v-6h4v6h5V10");
export const IconAlert = P("M12 3l10 18H2zM12 10v5M12 18h.01");
export const IconCheck = P("M20 6L9 17l-5-5");
export const IconDevices = P("M3 5h13v10H3zM1 19h17M19 8h3v11h-3z");
export const IconFolder = P("M3 6h6l2 2h10v11H3z");
export const IconGear = P("M12 15a3 3 0 100-6 3 3 0 000 6zM19 12a7 7 0 00-.1-1.3l2-1.5-2-3.4-2.3.9a7 7 0 00-2.2-1.3L14 3h-4l-.4 2.4a7 7 0 00-2.2 1.3l-2.3-.9-2 3.4 2 1.5A7 7 0 005 12c0 .4 0 .9.1 1.3l-2 1.5 2 3.4 2.3-.9c.7.6 1.4 1 2.2 1.3L10 21h4l.4-2.4c.8-.3 1.5-.7 2.2-1.3l2.3.9 2-3.4-2-1.5c.1-.4.1-.9.1-1.3z");
export const IconUser = P("M12 12a4 4 0 100-8 4 4 0 000 8zM4 21a8 8 0 0116 0");
export const IconMerge = P("M6 3v6a6 6 0 006 6h6M6 21V9M15 12l3 3-3 3");
export const IconChevron = P("M9 6l6 6-6 6");
export const IconInfo = P("M12 8h.01M11 12h1v5h1M12 22a10 10 0 100-20 10 10 0 000 20z");
export const IconWarn = IconAlert;
export const IconFox = (p: { class?: string }) => (
  <svg viewBox="0 0 32 32" aria-hidden="true" {...p}>
    <rect width="32" height="32" rx="7" fill="#c2410c" />
    <path d="M7 9l5 4h8l5-4v9c0 4-4 7-9 7s-9-3-9-7z" fill="#fff" />
    <circle cx="12.5" cy="17" r="1.4" fill="#c2410c" />
    <circle cx="19.5" cy="17" r="1.4" fill="#c2410c" />
  </svg>
);

export function Spinner({ label }: { label?: string }) {
  return (
    <span role="status" aria-live="polite">
      <span class="spin" aria-hidden="true" />
      <span class="sr">{label ?? "Loading"}</span>
    </span>
  );
}
export const Loading = ({ what = "Loading…" }: { what?: string }) => (
  <div class="loading">
    <Spinner label={what} /> <span aria-hidden="true">{what}</span>
  </div>
);

export function ErrorBox({ error, retry, what }: { error: Error; retry?: () => void; what?: string }) {
  return (
    <div class="banner bad" role="alert">
      <IconAlert />
      <div>
        <div class="t">{what ?? "Something went wrong"}</div>
        <div class="d">{error.message}</div>
        {retry && (
          <p style="margin-top:8px">
            <button class="btn sm" onClick={retry}>
              Try again
            </button>
          </p>
        )}
      </div>
    </div>
  );
}

export function Empty({ title, children }: { title: string; children?: ComponentChildren }) {
  return (
    <div class="empty card">
      <h3>{title}</h3>
      {children}
    </div>
  );
}

export function Banner({ level, title, children }: { level: "ok" | "warn" | "bad" | "info"; title: string; children?: ComponentChildren }) {
  const I = level === "ok" ? IconCheck : level === "info" ? IconInfo : IconAlert;
  return (
    <div class={"banner " + level} role={level === "bad" ? "alert" : "status"}>
      <I />
      <div>
        <div class="t">{title}</div>
        {children && <div class="d">{children}</div>}
      </div>
    </div>
  );
}

export function Pill({ level, children, title }: { level: "ok" | "warn" | "bad" | "info" | "neutral"; children: ComponentChildren; title?: string }) {
  return (
    <span class={"pill " + level} title={title}>
      {children}
    </span>
  );
}

/** The one status of a profile: a check and "Synced 3 min ago" when all is well, else a pill; the tooltip says what it means. */
export function HealthMark({ h, at }: { h: Health; at?: number | null }) {
  if (h.level === "ok")
    return (
      <span class="okmark" title={h.tip}>
        <IconCheck /> {at ? <>Synced <Time ms={at} /></> : h.label}
      </span>
    );
  return (
    <Pill level={h.level} title={h.tip}>
      {h.label}
    </Pill>
  );
}

export function Chip({ family, absent }: { family: string; absent?: boolean }) {
  return <span class={`chip ${family}${absent ? " absent" : ""}`}>{familyName(family)}</span>;
}

/** "/home/me/.mozilla/firefox" becomes "…/.mozilla/firefox" (the last two segments); the full path stays in the tooltip. */
export function shortPath(p: string, keep = 2): string {
  const parts = p.split(/[\\/]+/).filter(Boolean);
  return parts.length <= keep ? p : "…/" + parts.slice(-keep).join("/");
}
export function Path({ path, keep = 2 }: { path: string; keep?: number }) {
  return (
    <span class="path" title={path}>
      {shortPath(path, keep)}
    </span>
  );
}

/** A calm success line: a check and a sentence, optionally with details behind a visible "Details" toggle. */
export function StatusLine({ title, children, details }: { title: string; children?: ComponentChildren; details?: ComponentChildren }) {
  return (
    <div class="statusline" role="status">
      <IconCheck />
      <div>
        <div>
          <span class="t">{title}</span>
          {children && <span class="d"> {children}</span>}
        </div>
        {details && (
          <details class="more">
            <summary>Details</summary>
            {details}
          </details>
        )}
      </div>
    </div>
  );
}

/**
 * A moment, the one way it is shown: "3 min ago" (ticking every 30 s), or with `exact` the local time ("today at
 * 14:26"). The tooltip, and for screen readers a hidden text, hold the full local time with its zone.
 */
export function Time({ ms, prefix, exact }: { ms: number | null | undefined; prefix?: string; exact?: boolean }) {
  const now = useNow();
  const full = exactTime(ms);
  // two months back a count of days says nothing any more
  const shown = exact ? localTime(ms, now) : ms && now - ms >= 60 * 86_400_000 ? localDate(ms) : relTime(ms, now);
  return (
    <time dateTime={ms ? new Date(ms).toISOString() : undefined} title={full}>
      {prefix}
      {shown}
      {ms ? <span class="sr"> ({full})</span> : null}
    </time>
  );
}

/** Puts text on the clipboard. A content blocker can switch the modern call off, so the older one is tried as well. */
async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const t = document.createElement("textarea");
    t.value = text;
    t.setAttribute("readonly", "");
    t.style.cssText = "position:fixed;opacity:0";
    const had = document.activeElement as HTMLElement | null;
    (had?.closest("dialog") ?? document.body).appendChild(t);
    t.select();
    try {
      return document.execCommand("copy");
    } catch {
      return false;
    } finally {
      t.remove();
      had?.focus();
    }
  }
}

/** A button that copies `text` to the clipboard and says "Copied" for a moment, or that it did not work. */
export function CopyButton({ text, label = "Copy", what, size = " sm" }: { text: string; label?: string; what?: string; size?: "" | " sm" }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => () => void (timer.current && clearTimeout(timer.current)), []);
  const copy = async () => {
    const ok = await copyText(text);
    setState(ok ? "copied" : "failed");
    if (timer.current) clearTimeout(timer.current);
    timer.current = setTimeout(() => setState("idle"), 2500);
  };
  return (
    <button type="button" class={"btn" + size + " copybtn" + (state === "copied" ? " done" : "")} onClick={copy} aria-label={what ? `${label} ${what}` : label} data-testid="copy-btn">
      {state === "copied" ? <IconCheck /> : null}
      <span aria-live="polite">{state === "copied" ? "Copied" : state === "failed" ? "Copy failed, select it by hand" : label}</span>
    </button>
  );
}

/** A command in a code box with its Copy button. */
export function CommandBox({ cmd, what = "command" }: { cmd: string; what?: string }) {
  return (
    <div class="cmdbox" data-testid="cmdbox">
      <code>{cmd}</code>
      <CopyButton text={cmd} what={"the " + what} />
    </div>
  );
}

export type InstallOS = "linux" | "windows";

/** The system the browser runs on, for the install tab to start on (the page is often opened on the new computer). */
export function guessOS(ua: string = typeof navigator === "undefined" ? "" : navigator.userAgent): InstallOS {
  return /Windows/i.test(ua) ? "windows" : "linux";
}

/** The install command for Linux or Windows, with a switch between the two. */
export function InstallCommands({ origin, initial }: { origin: string; initial?: InstallOS }) {
  const [os, setOS] = useState<InstallOS>(initial ?? guessOS());
  return (
    <div class="install" data-testid="install">
      <div class="tabs" role="tablist" aria-label="System of the new computer">
        {(
          [
            ["linux", "Linux"],
            ["windows", "Windows"],
          ] as [InstallOS, string][]
        ).map(([k, label]) => (
          <button key={k} role="tab" aria-selected={os === k} data-testid={"install-" + k} onClick={() => setOS(k)}>
            {label}
          </button>
        ))}
      </div>
      {os === "linux" ? (
        <>
          <ol class="how small">
            <li>Press Copy.</li>
            <li>Open the program called <strong>Terminal</strong>.</li>
            <li>Press Ctrl+Shift+V, then Enter. foxsync opens by itself.</li>
          </ol>
          <CommandBox cmd={`curl -fsSL ${origin}/install.sh | sh`} what="install command" />
        </>
      ) : (
        <>
          <ol class="how small">
            <li>Press Copy.</li>
            <li>
              Open the Start menu, type <strong>PowerShell</strong> and press Enter.
            </li>
            <li>Press Ctrl+V, then Enter. foxsync opens by itself.</li>
          </ol>
          <CommandBox cmd={`irm ${origin}/install.ps1 | iex`} what="install command" />
          <p class="small muted">
            Installs foxsync for your Windows user (Windows 10 or 11, 64-bit), starts it when you sign in and adds a Start
            menu shortcut. foxsync is not code-signed yet, so Windows may name the publisher as unknown.
          </p>
        </>
      )}
    </div>
  );
}

export interface Crumb {
  label: string;
  href?: string;
}

/** "Overview / Name": every link goes up one level; the last item is the current page. */
export function Crumbs({ items }: { items: Crumb[] }) {
  return (
    <nav class="crumbs" aria-label="Breadcrumb" data-testid="crumbs">
      <ol>
        {items.map((c, i) => (
          <li key={i} aria-current={i === items.length - 1 ? "page" : undefined}>
            {c.href && i < items.length - 1 ? <a href={c.href}>{c.label}</a> : <span>{c.label}</span>}
          </li>
        ))}
      </ol>
    </nav>
  );
}

// The page (hash) whose heading last took the focus. A heading is focused when the page changes (screen readers
// announce the new page), never when the same page re-renders or re-mounts during a background refresh: that would
// pull the keyboard focus away from where the user is (it did, on the overview's periodic refresh).
let focusedFor: string | null = null;

export function PageHead({ title, sub, children, crumbs }: { title: string; sub?: ComponentChildren; children?: ComponentChildren; crumbs?: Crumb[] }) {
  const ref = useRef<HTMLHeadingElement>(null);
  // a layout effect: the focus moves before the page is painted, so it can never land after the user (or a test)
  // already started to Tab through the new page (a plain effect ran late under load and pulled the focus back)
  // the administrator's pages name their browser tab, so that several can be told apart: "Name, Accounts, foxsync"
  const up = crumbs && crumbs.length > 1 ? crumbs[0]!.label : "";
  useEffect(() => {
    if (location.hash.startsWith("#/admin")) document.title = [title, up, "foxsync"].filter(Boolean).join(", ");
  }, [title, up]);
  useLayoutEffect(() => {
    const page = location.hash.split("?")[0] + "|" + title;
    if (page === focusedFor) return;
    focusedFor = page;
    ref.current?.focus({ preventScroll: true });
  }, [title]);
  // the admin pages name the browser tab: "Ingrid Ruud, Accounts, foxsync"
  useEffect(() => {
    if (!location.hash.startsWith("#/admin")) return;
    const above = (crumbs ?? []).slice(0, -1).map((c) => c.label).filter((l) => l !== "Admin");
    document.title = [title, ...above.reverse(), "foxsync"].join(", ");
  });
  return (
    <>
      {crumbs && crumbs.length > 0 && <Crumbs items={crumbs} />}
      <div class="page-head">
        <div>
          <h1 ref={ref} tabIndex={-1}>
            {title}
          </h1>
          {sub && <div class="sub">{sub}</div>}
        </div>
        {children && <div class="actions">{children}</div>}
      </div>
    </>
  );
}

/**
 * A closed card in the look of the overview's profile cards: what it is and the fact worth knowing outside, the rest
 * behind it. The whole line opens it; the button is what the keyboard and screen readers use.
 */
export function FoldCard({ id, title, fact, children }: { id: string; title: string; fact?: ComponentChildren; children: ComponentChildren }) {
  const [open, setOpen] = useState(false);
  const body = "fold-" + id;
  return (
    <section class={"card pcard fold" + (open ? " open" : "")} aria-labelledby={body + "-t " + body + "-f"} data-testid={"fold-" + id}>
      <header
        class="pline"
        onClick={(e) => {
          if (!(e.target as Element).closest("a, button")) setOpen(!open);
        }}
      >
        <button type="button" class="ptoggle" aria-expanded={open} aria-controls={body} aria-labelledby={body + "-t " + body + "-f"} onClick={() => setOpen(!open)}>
          <IconChevron />
        </button>
        <h2 id={body + "-t"}>{title}</h2>
        <span class="pstatus muted" id={body + "-f"}>
          {fact}
        </span>
      </header>
      <div id={body} class="fold-body" hidden={!open}>
        {children}
      </div>
    </section>
  );
}

// ---- the keyboard's place ----
/**
 * Remember where the keyboard is, before something takes it away (a dialog opens, a row's action runs). The returned
 * function gives it back: to that element, or when it is gone to the next row (else the one before), or to the page's
 * title. It goes on watching for a while, because a list reloads after the action; anything the person does ends it.
 */
export function holdFocus(el: Element | null = document.activeElement): () => void {
  const row = el?.closest("tr, li, article");
  const near: Element[] = [];
  for (let s = row?.nextElementSibling; s; s = s.nextElementSibling) near.push(s);
  for (let s = row?.previousElementSibling; s; s = s.previousElementSibling) near.push(s);
  const give = () => {
    const now = document.activeElement;
    if (now && now !== document.body && now.isConnected) return; // somewhere sensible already
    const old = el as HTMLButtonElement | null;
    if (old?.isConnected && old !== document.body) {
      if (!old.disabled) old.focus(); // busy: the next change of the page tries again
      return;
    }
    for (const n of near) {
      const to = n.isConnected ? n.querySelector<HTMLElement>("a[href], button:not(:disabled), input:not(:disabled), select") : null;
      if (to) return to.focus();
    }
    document.querySelector<HTMLElement>("main h1[tabindex], h1[tabindex]")?.focus();
  };
  return () => {
    const seen = new MutationObserver(give);
    const stop = () => {
      seen.disconnect();
      window.clearTimeout(timer);
      removeEventListener("keydown", stop, true);
      removeEventListener("pointerdown", stop, true);
    };
    const timer = window.setTimeout(stop, 10_000);
    // after the dialog or the button is really gone
    window.setTimeout(() => {
      give();
      seen.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["disabled"] });
      addEventListener("keydown", stop, true);
      addEventListener("pointerdown", stop, true);
    });
  };
}

// ---- dialogs ----
export function Dialog({ title, children, onClose, footer, label }: { title: string; children: ComponentChildren; onClose: () => void; footer: ComponentChildren; label?: string }) {
  const ref = useRef<HTMLDialogElement>(null);
  // taken while rendering the first time: the dialog has not taken the focus yet
  const [back] = useState(() => holdFocus());
  useEffect(() => {
    const d = ref.current;
    if (d && !d.open) d.showModal();
    return () => {
      if (d?.open) d.close();
      back();
    };
  }, []);
  // the close event comes a frame later: a dialog that is gone must not close the one opened meanwhile
  return (
    <dialog ref={ref} aria-label={label ?? title} onCancel={(e) => (e.preventDefault(), onClose())} onClose={(e) => (e.currentTarget as HTMLDialogElement).isConnected && onClose()}>
      <div class="dlg-body">
        <h2>{title}</h2>
        {children}
      </div>
      <div class="dlg-foot">{footer}</div>
    </dialog>
  );
}

export interface ConfirmProps {
  title: string;
  children: ComponentChildren;
  confirmLabel: string;
  danger?: boolean;
  /** a sensitive action: the button has this label ("Hold to …") and must be held instead of clicked */
  hold?: string;
  /** the user must type this exactly to enable the button */
  typeToConfirm?: string;
  /** a typed value checked by `match` (the dialog does not reveal the expected value); onConfirm gets what was typed */
  entry?: { label: string; placeholder?: string; hint?: string; match: (typed: string) => boolean };
  onConfirm: (typed: string) => Promise<void>;
  onClose: () => void;
  /** something in the dialog still has to be answered */
  blocked?: boolean;
}
export function ConfirmDialog(p: ConfirmProps) {
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [tries, setTries] = useState(0); // a new hold button after a failure
  const ok = !p.blocked && (!p.typeToConfirm || typed.trim() === p.typeToConfirm) && (!p.entry || p.entry.match(typed));
  const run = async () => {
    setBusy(true);
    setErr(null);
    try {
      await p.onConfirm(typed);
      p.onClose();
    } catch (e) {
      setErr((e as Error).message);
      setBusy(false);
      setTries((n) => n + 1);
    }
  };
  return (
    <Dialog
      title={p.title}
      onClose={() => !busy && p.onClose()}
      footer={
        <>
          <button class="btn" onClick={p.onClose} disabled={busy}>
            Cancel
          </button>
          {p.hold && ok ? (
            <HoldButton key={tries} label={p.hold} busyLabel={p.confirmLabel + "…"} onDone={() => void run()} />
          ) : (
            <button class={"btn " + (p.hold ? "hold" : p.danger ? "danger solid" : "primary")} disabled={!ok || busy} onClick={run}>
              {busy && <Spinner />} {p.hold ?? p.confirmLabel}
            </button>
          )}
        </>
      }
    >
      <div class="stack">
        {p.children}
        {p.typeToConfirm && (
          <label class="field">
            Type <code>{p.typeToConfirm}</code> to confirm
            <input class="input" value={typed} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} autocomplete="off" spellcheck={false} />
          </label>
        )}
        {p.entry && (
          <label class="field">
            {p.entry.label}
            <input class="input mono" value={typed} placeholder={p.entry.placeholder} onInput={(e) => setTyped((e.target as HTMLInputElement).value)} autocomplete="off" spellcheck={false} />
            {typed.trim() !== "" && !ok && <span class="muted small" role="status">{p.entry.hint ?? "Does not match yet."}</span>}
          </label>
        )}
        {err && (
          <div class="banner bad" role="alert">
            <IconAlert />
            <div class="d">{err}</div>
          </div>
        )}
      </div>
    </Dialog>
  );
}

/** How long a HoldButton must be held. */
export const HOLD_MS = 3000;

/**
 * The button for sensitive actions: outlined red, and it acts only after being held for 3 seconds while it fills from the
 * left. Letting go, leaving the button or losing focus cancels. Works with mouse, touch, and Space or Enter held down.
 * Assistive technology cannot hold: its click (no pointer or key before it) asks for a second one instead.
 */
export function HoldButton({ label, busyLabel, onDone, class: cls = "", title }: { label: string; busyLabel?: string; onDone: () => void; class?: string; title?: string }) {
  const [state, setState] = useState<"idle" | "holding" | "done">("idle");
  const [hint, setHint] = useState("");
  const timer = useRef<number | undefined>(undefined);
  const armed = useRef(0); // when an assistive click asked for the second one
  const physical = useRef(false); // the coming click belongs to a pointer or key press
  const stop = () => {
    window.clearTimeout(timer.current);
    timer.current = undefined;
  };
  useEffect(() => stop, []);
  // the word after a short press goes away again
  useEffect(() => {
    if (hint !== "Hold for 3 seconds") return;
    const t = window.setTimeout(() => setHint(""), 5000);
    return () => window.clearTimeout(t);
  }, [hint]);
  const button = useRef<HTMLButtonElement>(null);
  const finish = () => {
    stop();
    setHint("");
    setState("done");
    // the button goes dead, often with its whole row: the keyboard must not start again at the top (a dialog does it itself)
    const back = button.current && !button.current.closest("dialog") && document.activeElement === button.current ? holdFocus(button.current) : null;
    onDone();
    back?.();
  };
  const start = () => {
    if (state !== "idle" || timer.current !== undefined) return;
    physical.current = true;
    setHint("");
    setState("holding");
    timer.current = window.setTimeout(finish, HOLD_MS);
  };
  const cancel = () => {
    if (timer.current === undefined) return;
    stop();
    setState("idle");
    setHint("Hold for 3 seconds");
    window.setTimeout(() => (physical.current = false), 50); // its click, if any, comes right after the release
  };
  const click = () => {
    if (physical.current) {
      physical.current = false;
      return;
    }
    if (state !== "idle") return;
    if (Date.now() - armed.current < 10_000) return finish();
    armed.current = Date.now();
    setHint("Press again to confirm");
  };
  const isKey = (e: KeyboardEvent) => e.key === " " || e.key === "Enter";
  const text = state === "done" ? (busyLabel ?? label) : label;
  return (
    <span class="holdwrap">
      <button
        ref={button}
        type="button"
        class={`btn hold ${state} ${cls}`}
        style={{ "--hold": `${HOLD_MS}ms` } as any}
        title={title ?? "Hold for 3 seconds"}
        disabled={state === "done"}
        onPointerDown={(e: PointerEvent) => {
          if (e.isPrimary && e.button === 0) start();
        }}
        onPointerUp={cancel}
        onPointerLeave={cancel}
        onPointerCancel={cancel}
        onKeyDown={(e: KeyboardEvent) => {
          if (!isKey(e)) return;
          e.preventDefault();
          if (!e.repeat) start();
        }}
        onKeyUp={(e: KeyboardEvent) => {
          if (!isKey(e)) return;
          e.preventDefault();
          cancel();
          physical.current = false;
        }}
        onBlur={cancel}
        onContextMenu={(e: Event) => e.preventDefault()}
        onClick={click}
      >
        <span>{text}</span>
        <span class="hold-fill" aria-hidden="true">
          {text}
        </span>
      </button>
      <span class="hold-hint" role="status">
        {hint}
      </span>
    </span>
  );
}

/** Ends the Cloudflare Access session of this browser (web app only; the local app has no sign-in). */
export function SignOut({ class: cls }: { class?: string }) {
  return <HoldButton label="Hold to sign out" busyLabel="Signing out…" class={cls} title="Hold for 3 seconds to sign out" onDone={() => window.location.assign("/cdn-cgi/access/logout")} />;
}

export function Toasts() {
  const ts = useToasts();
  return (
    <div class="toasts" aria-live="polite">
      {ts.map((t) => (
        <div key={t.id} class={"toast" + (t.error ? " error" : "")} role={t.error ? "alert" : "status"}>
          <span class="tx">{t.text}</span>
          {t.action && (
            <button
              class="btn sm"
              onClick={() => {
                dismissToast(t.id);
                t.action!.run();
              }}
            >
              {t.action.label}
            </button>
          )}
          <button class="x" onClick={() => dismissToast(t.id)} aria-label="Dismiss message" title="Dismiss">
            ×
          </button>
        </div>
      ))}
    </div>
  );
}

/** Runs an async action, tracking busy state and surfacing the error text. */
export function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [progress, setProgress] = useState<string[]>([]);
  const run = async <T,>(fn: (onProgress: (l: string[]) => void) => Promise<T>): Promise<T | undefined> => {
    setBusy(true);
    setError(null);
    setProgress([]);
    try {
      return await fn(setProgress);
    } catch (e) {
      setError(e as Error);
      return undefined;
    } finally {
      setBusy(false);
    }
  };
  return { busy, error, progress, run, clear: () => setError(null) };
}

export function ProgressLines({ lines }: { lines: string[] }) {
  if (!lines.length) return null;
  return (
    <div class="progress" aria-live="polite">
      {lines.map((l, i) => (
        <div key={i}>{l}</div>
      ))}
    </div>
  );
}

/** A Refresh button with a spinner while loading and the time of the last successful load. */
export function RefreshBar({ onRefresh, loading, updatedAt, label = "Refresh" }: { onRefresh: () => void; loading: boolean; updatedAt: number | null; label?: string }) {
  // Background polls also set `loading`; only a click shows the spinner, so the bar does not flicker every few seconds.
  const [clicked, setClicked] = useState(false);
  useEffect(() => {
    if (!loading) setClicked(false);
  }, [loading]);
  const busy = clicked && loading;
  return (
    <span class="refreshbar">
      <button
        class="btn"
        onClick={() => {
          setClicked(true);
          onRefresh();
        }}
        disabled={busy}
        aria-busy={busy}
        data-testid="refresh"
      >
        {busy && <Spinner label="Refreshing" />} {label}
      </button>
      <span class="stamp" data-testid="updated-stamp" aria-live="polite">
        {updatedAt ? "Updated " + clockSec(updatedAt) : ""}
      </span>
    </span>
  );
}

/** The one line about personal data, on the website's sign-up and account pages. */
export function PrivacyLine() {
  return (
    <p class="muted small">
      <a href="https://github.com/Leander-Andersen/foxsync/blob/main/docs/PRIVACY.md" target="_blank" rel="noopener noreferrer">
        Privacy: what a foxsync server stores about invitations and mail
      </a>
    </p>
  );
}
