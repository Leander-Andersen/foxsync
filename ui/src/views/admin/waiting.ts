// How many sign-up requests wait, for the number in the admin menu.
import { useEffect, useState } from "preact/hooks";
import { remote } from "../../store";

let count = 0;
const subs = new Set<(n: number) => void>();

/** Ask the server again: on every admin page change and after a decision. A failure leaves the old number. */
export function recountSignups(): void {
  remote()
    .admin.signupsPage({ status: "pending", q: "", limit: 1, cursor: null })
    .then((p) => {
      count = p.total;
      subs.forEach((f) => f(count));
    })
    .catch(() => {});
}

export function useWaitingSignups(page: string): number {
  const [n, setN] = useState(count);
  useEffect(() => {
    subs.add(setN);
    setN(count);
    return () => void subs.delete(setN);
  }, []);
  useEffect(() => recountSignups(), [page]);
  return n;
}
