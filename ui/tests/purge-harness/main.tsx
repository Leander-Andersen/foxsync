// The two components of DESIGN section 93 on a page of their own, for tests/purge.mjs.
import { render } from "preact";
import { makeRemote } from "../../src/backend";
import { purgeApi } from "../../src/purgeApi";
import { setBackend, useAsync } from "../../src/store";
import "../../src/styles.css";
import { Toasts } from "../../src/ui";
import { NewKey } from "../../src/views/NewKey";
import { RemoveForGood } from "../../src/views/RemoveDeleted";

setBackend(makeRemote());

function Page() {
  const q = useAsync(() => purgeApi.deletedProfiles(), []);
  return (
    <main style="max-width:700px;margin:auto;padding:16px">
      <div class="card pad stack">
        {q.data?.map((p) => (
          <div class="row" key={p.id} data-testid="deleted-row">
            <strong>{p.name}</strong>
            <span class="right">
              <RemoveForGood id={p.id} name={p.name} onDone={q.reload} />
            </span>
          </div>
        ))}
      </div>
      <NewKey />
      <Toasts />
    </main>
  );
}
render(<Page />, document.getElementById("app")!);
