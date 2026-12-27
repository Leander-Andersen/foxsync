import { useState } from "preact/hooks";
import { Email } from "../../email";
import { remote, toast, useAsync } from "../../store";
import type { AdminEntry } from "../../adminapi/accounts";
import { ConfirmDialog, ErrorBox, Loading, PageHead, Pill, Time, useAction } from "../../ui";

const adm = () => remote().admin;

export function Admins() {
  const q = useAsync(() => adm().admins(), []);
  const [email, setEmail] = useState("");
  const [removing, setRemoving] = useState<AdminEntry | null>(null);
  const a = useAction();
  const add = async () => {
    const ok = await a.run(async () => {
      await adm().addAdmin(email.trim());
      return true;
    });
    if (ok) {
      toast(`${email.trim()} is now an admin.`);
      setEmail("");
      q.reload();
    }
  };
  return (
    <>
      <PageHead title="Admins" sub="Admins see account metadata and can manage accounts. They never see profile contents.">
        <button class="btn" onClick={q.reload} disabled={q.loading}>
          Refresh
        </button>
      </PageHead>
      {q.error && <ErrorBox error={q.error} retry={q.reload} what="The administrators could not be loaded" />}
      {q.loading && !q.data && <Loading what="Loading admins…" />}
      {q.data && (
        <div class="card scroll-x">
          <table class="t stackable" aria-label="Admins">
            <thead>
              <tr>
                <th class="col-mail">Email address</th>
                <th>Added</th>
                <th>Kind</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((x) => (
                <tr key={x.email}>
                  <td data-label="Email address">
                    <strong>
                      <Email value={x.email} />
                    </strong>
                  </td>
                  <td data-label="Added">
                    {x.added_at ? (
                      <>
                        <Time ms={x.added_at} /> {x.added_by && <span class="muted small">
                            by <Email value={x.added_by} />
                          </span>}
                      </>
                    ) : (
                      <span class="muted">server configuration</span>
                    )}
                  </td>
                  <td data-label="Kind">
                    {x.bootstrap ? (
                      <Pill level="info" title="Set in the server configuration; always an admin; cannot be removed here">
                        Set on the server
                      </Pill>
                    ) : (
                      <Pill level="neutral">Added here</Pill>
                    )}
                  </td>
                  <td>
                    {x.removable ? (
                      <button class="btn sm danger" onClick={() => setRemoving(x)}>
                        Remove…
                      </button>
                    ) : (
                      <span class="muted small">cannot be removed</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <section class="block" aria-label="Add an admin">
        <header>
          <h2>Add an admin</h2>
        </header>
        <div class="card pad">
          <div class="row">
            <label class="sr" for="admin-email">
              Admin email address
            </label>
            <input id="admin-email" class="input" type="email" placeholder="name@example.org" value={email} style="max-width:320px" onInput={(e) => setEmail((e.target as HTMLInputElement).value)} onKeyDown={(e) => e.key === "Enter" && email.trim() && add()} />
            <button class="btn primary" disabled={!email.trim() || a.busy} onClick={add}>
              Add admin
            </button>
          </div>
          <p class="muted small" style="margin-top:8px">
            The person must still sign in through Cloudflare Access with that email address. Being an admin gives no access to anyone's profile data.
          </p>
          {a.error && <ErrorBox error={a.error} what="Could not add the admin" />}
        </div>
      </section>
      {removing && (
        <ConfirmDialog
          title={`Remove ${removing.email} as admin?`}
          confirmLabel="Remove admin"
          hold="Hold to remove admin"
          onClose={() => setRemoving(null)}
          onConfirm={async () => {
            await adm().removeAdmin(removing.email);
            toast(`${removing.email} is no longer an admin.`);
            q.reload();
          }}
        >
          <p class="small">They keep their own account but lose the admin section. The last admin cannot be removed unless a server-configured admin exists.</p>
        </ConfirmDialog>
      )}
    </>
  );
}
