import { ENROLL_CODE_MINUTES } from "../../format";
import { fingerprint } from "../../fingerprint";
import { remote, useAsync } from "../../store";
import type { Enrollment } from "../../types";
import { CopyButton, Empty, ErrorBox, Loading, PageHead, Time } from "../../ui";

const adm = () => remote().admin;
const approvePage = () => location.origin + "/app/#/enroll";

export function Codes() {
  const q = useAsync(() => adm().enrollments(), []);
  return (
    <>
      <PageHead title="Computers waiting for approval" sub="Computers that wait for approval. Each person approves their own computer, signed in with their own address.">
        <button class="btn" onClick={q.reload} disabled={q.loading}>
          Refresh
        </button>
      </PageHead>
      {q.error && <ErrorBox error={q.error} retry={q.reload} />}
      {q.loading && !q.data && <Loading what="Loading…" />}
      {q.data && q.data.length === 0 && (
        <Empty title="Nobody is waiting">
          <p>Codes appear when someone sets up foxsync on a new computer. They expire after {ENROLL_CODE_MINUTES} minutes.</p>
        </Empty>
      )}
      {q.data && q.data.length > 0 && (
        <div class="card scroll-x">
          <table class="t stackable" aria-label="Computers waiting for approval">
            <thead>
              <tr>
                <th>Code</th>
                <th>Computer</th>
                <th>Key fingerprint</th>
                <th>Asked</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {q.data.map((e: Enrollment) => (
                <tr key={e.user_code}>
                  <td data-label="Code">
                    <code>{e.user_code}</code>
                  </td>
                  <td data-label="Computer">{e.name}</td>
                  <td data-label="Key fingerprint">
                    <code>{fingerprint(e.pubkey)}</code>
                  </td>
                  <td data-label="Asked">
                    <Time ms={e.created_at} />
                  </td>
                  <td>
                    <a class="btn sm" href={`#/enroll?code=${encodeURIComponent(e.user_code)}`}>
                      This is my computer…
                    </a>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <div class="row other-computer" data-testid="other-computer">
        <span class="wrapany">
          Somebody else's computer? Ask them to open <strong class="wrapany">{approvePage()}</strong>, sign in and type the code. If you approve it, it joins your account, not theirs.
        </span>
        <CopyButton text={approvePage()} what="address" />
      </div>
      <p class="muted small" style="margin-top:12px">
        To remove a computer that is already connected, open its account under <a href="#/admin/accounts">Accounts</a> and choose Remove.
      </p>
    </>
  );
}
