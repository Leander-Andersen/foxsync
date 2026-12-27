import { useEffect } from "preact/hooks";
import { go } from "../../store";
import { Empty } from "../../ui";
import { UpdateControl } from "../UpdateControl";
import { AccountDetail } from "./AccountDetail";
import { Accounts } from "./Accounts";
import { Admins } from "./Admins";
import { Audit } from "./Audit";
import { Codes } from "./Codes";
import { Deletions } from "./Deletion";
import { DeviceDetail } from "./DeviceDetail";
import { DeviceRefused } from "./DeviceRefused";
import { Devices } from "./Devices";
import { DiagAdmin } from "./Diagnostics";
import { Invites } from "./Invites";
import { Mail } from "./Mail";
import { BlockSetup } from "./SettingsKey";
import { Signups } from "./Signups";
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
      { page: "devices", label: "Devices" },
      { page: "enrollments", label: "Pending codes" },
      { page: "updates", label: "Updates" },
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
      { page: "audit", label: "Audit log" },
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
        <View page={page} id={parts[2]} />
      </div>
    </div>
  );
}

/** A list on the left; on narrow screens one select (styles/admin.css shows one of the two). */
function AdminNav({ page }: { page: string }) {
  const listed = SHOWN.some((g) => g.items.some((i) => i.page === page));
  const waiting = useWaitingSignups(page);
  const count = (p: string) => (p === "signups" ? waiting : 0);
  return (
    <>
      <nav class="admin-nav" aria-label="Administration">
        {SHOWN.map((g) => (
          <div key={g.heading}>
            <p class="admin-nav-head">{g.heading}</p>
            <ul>
              {g.items.map((i) => (
                <li key={i.page}>
                  <a href={"#/admin/" + i.page} aria-current={page === i.page ? "page" : undefined}>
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
      <label class="field admin-pick">
        Section
        <select class="input" value={listed ? page : ""} onChange={(e) => go("/admin/" + (e.target as HTMLSelectElement).value)}>
          {!listed && (
            <option value="" disabled>
              Choose a section…
            </option>
          )}
          {SHOWN.map((g) => (
            <optgroup key={g.heading} label={g.heading}>
              {g.items.map((i) => (
                <option key={i.page} value={i.page}>
                  {i.label}
                  {count(i.page) > 0 ? ` (${count(i.page)} waiting)` : ""}
                </option>
              ))}
            </optgroup>
          ))}
        </select>
      </label>
    </>
  );
}

function View({ page, id }: { page: string; id: string | undefined }) {
  switch (page) {
    case "accounts":
      return id ? <AccountDetail id={id} /> : <Accounts />;
    case "diagnostics":
      return <DiagAdmin />;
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
    case "mail":
      return <Mail />;
    case "audit":
      return <Audit />;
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
