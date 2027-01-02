import { ProfileStoragePage } from "./Storage";
import { useEffect, useRef, useState } from "preact/hooks";
import { Empty } from "../../ui";
import { UpdateControl } from "../UpdateControl";
import { AccountDetail } from "./AccountDetail";
import { Accounts } from "./Accounts";
import { Admins } from "./Admins";
import { Audit } from "./Audit";
import { Codes } from "./Codes";
import { CostDetails, CostsPage } from "./Costs";
import { Deletions } from "./Deletion";
import { DeviceDetail } from "./DeviceDetail";
import { DeviceRefused } from "./DeviceRefused";
import { Devices } from "./Devices";
import { DiagAdmin } from "./Diagnostics";
import { Installers } from "./Installers";
import { Invites } from "./Invites";
import { Mail } from "./Mail";
import { BlockSetup } from "./SettingsKey";
import { Signups } from "./Signups";
import { PrivacyAdmin, PrivacyTodo } from "../privacy";
import { ReportPage, Reports, useOpenReports } from "./Reports";
import { Default } from "./backup/Default";
import { Groups } from "./backup/Groups";
import { Profiles } from "./backup/Profiles";
import { useWaitingSignups } from "./waiting";

interface Item {
  /** the address below #/admin/ */
  page: string;
  label: string;
  /** not built yet: the address works, the menu does not list it */
  hidden?: boolean;
}

/** The menu in its four groups. A group without a listed page has no heading. */
const MENU: { heading: string; items: Item[] }[] = [
  {
    heading: "People",
    items: [
      { page: "accounts", label: "Accounts" },
      { page: "signups", label: "Sign-up requests" },
      { page: "invites", label: "Invitations" },
      { page: "admins", label: "Admins" },
    ],
  },
  {
    heading: "Computers",
    items: [
      { page: "devices", label: "Computers" },
      { page: "enrollments", label: "Waiting for approval" },
      { page: "updates", label: "Updates" },
      { page: "installers", label: "Installers" },
    ],
  },
  {
    heading: "Backup",
    items: [
      { page: "backup/profiles", label: "Profiles" },
      { page: "backup/groups", label: "Groups" },
      { page: "backup/default", label: "Default settings" },
    ],
  },
  {
    heading: "Server",
    items: [
      { page: "mail", label: "Mail" },
      { page: "privacy", label: "Privacy" },
      { page: "audit", label: "Audit log" },
      { page: "costs", label: "Costs" },
      { page: "reports", label: "Problem reports" },
      { page: "diagnostics", label: "Diagnostics" },
    ],
  },
];

const SHOWN = MENU.map((g) => ({ heading: g.heading, items: g.items.filter((i) => !i.hidden) })).filter((g) => g.items.length > 0);

/** `#/admin`, `#/admin/backup` and the address from before 0.13 (`retention`) mean a page of their own. */
function pageOf(parts: string[]): string {
  const p = parts[1] ?? "accounts";
  if (p === "retention") return "backup/default";
  if (p === "backup") return "backup/" + (parts[2] ?? "profiles");
  return p;
}

export function Admin({ parts }: { parts: string[] }) {
  const page = pageOf(parts);
  const old = parts[1] === "retention";
  useEffect(() => {
    if (old) location.replace("#/admin/backup/default");
  }, [old]);
  return (
    <div class="admin">
      {/* the deletions belong to Accounts */}
      <AdminNav page={page === "deletions" ? "accounts" : page} />
      <div class="admin-page">
        <PrivacyTodo key={page} page={page} />
        <View page={page} id={parts[2]} sub={parts[3]} />
      </div>
    </div>
  );
}

/** A list on the left; on narrow screens the same list behind a button (styles/admin.css). */
function AdminNav({ page }: { page: string }) {
  const current = SHOWN.flatMap((g) => g.items).find((i) => i.page === page);
  const waiting = useWaitingSignups(page);
  const reports = useOpenReports(page);
  const count = (p: string) => (p === "signups" ? waiting : p === "reports" ? reports : 0);
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  useEffect(() => setOpen(false), [page]);
  return (
    <div
      class={"admin-menu" + (open ? " open" : "")}
      onKeyDown={(e) => {
        if (e.key !== "Escape" || !open) return;
        setOpen(false);
        button.current?.focus();
      }}
    >
      <button ref={button} type="button" class="btn admin-pick" aria-expanded={open} aria-controls="admin-nav" onClick={() => setOpen(!open)}>
        Section: {current?.label ?? "choose"}
        {waiting > 0 && (
          <span class="badge" aria-label={`, ${waiting} sign-up requests waiting`}>
            {waiting}
          </span>
        )}
        {reports > 0 && (
          <span class="badge" aria-label={`, ${reports} problem reports open`}>
            {reports}
          </span>
        )}
      </button>
      <nav class="admin-nav" id="admin-nav" aria-label="Administration">
        {SHOWN.map((g) => (
          <div key={g.heading}>
            <p class="admin-nav-head">{g.heading}</p>
            <ul>
              {g.items.map((i) => (
                <li key={i.page}>
                  {/* the link of the page one is on closes the list too */}
                  <a href={"#/admin/" + i.page} aria-current={page === i.page ? "page" : undefined} onClick={() => setOpen(false)}>
                    {i.label}
                    {count(i.page) > 0 && (
                      <span class="badge" aria-label={`, ${count(i.page)} waiting`}>
                        {count(i.page)}
                      </span>
                    )}
                  </a>
                </li>
              ))}
            </ul>
          </div>
        ))}
      </nav>
    </div>
  );
}

function View({ page, id, sub }: { page: string; id: string | undefined; sub: string | undefined }) {
  switch (page) {
    case "installers":
      return <Installers />;
    case "accounts":
      return id && sub ? <ProfileStoragePage account={id} profile={sub} /> : id ? <AccountDetail id={id} /> : <Accounts />;
    case "diagnostics":
      return <DiagAdmin />;
    case "reports":
      return id ? <ReportPage key={id} number={id} /> : <Reports />;
    case "deletions":
      return <Deletions id={id} />;
    case "invites":
      return <Invites sub={id} />;
    case "signups":
      return <Signups />;
    case "admins":
      return <Admins />;
    case "devices":
      return id === "refused" ? <DeviceRefused /> : id === "setup" ? <BlockSetup /> : id ? <DeviceDetail id={id} /> : <Devices />;
    case "enrollments":
      return <Codes />;
    case "updates":
      return <UpdateControl />;
    case "backup/profiles":
      return <Profiles />;
    case "backup/groups":
      return <Groups />;
    case "backup/default":
      return <Default />;
    case "privacy":
      return <PrivacyAdmin />;
    case "mail":
      return <Mail />;
    case "audit":
      return <Audit />;
    case "costs":
      return id ? <CostDetails key={id} id={id} /> : <CostsPage />;
    default:
      return (
        <Empty title="Nothing here">
          <p>
            <a href="#/admin">Back to the admin section</a>
          </p>
        </Empty>
      );
  }
}
