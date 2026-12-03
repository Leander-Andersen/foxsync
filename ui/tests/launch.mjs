// The local GUI is opened with a one-time launch code (http://127.0.0.1:<port>/#c=<code>), valid about a
// minute and usable once; the session token is never in a browser address. The e2e scripts pass the
// session address (http://127.0.0.1:<port>/#t=<token>, read from the 0600 ui-session.json); every
// navigation that should log a page in mints its own code here, exactly as `foxsync gui` / the tray do.
export async function launch(sessionUrl, route = "") {
  if (!sessionUrl.includes("#t=")) return sessionUrl; // not a session address: leave it alone
  const u = new URL(sessionUrl);
  const token = new URLSearchParams(u.hash.replace(/^#/, "")).get("t") ?? "";
  const res = await fetch(`http://${u.host}/local-api/launch`, {
    method: "POST",
    headers: { authorization: "Bearer " + token, "content-type": "application/json" },
    body: "{}",
  });
  if (!res.ok) throw new Error("launch: HTTP " + res.status);
  const { code } = await res.json();
  return `http://${u.host}/#c=${code}${route ? "&go=" + route : ""}`;
}
