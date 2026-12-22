import doctorSh from "../../agent/scripts/doctor.sh";
import doctorPs1 from "../../agent/scripts/doctor.ps1";

/**
 * The field check scripts, served as /doctor.sh and /doctor.ps1 (`curl -fsSL https://<server>/doctor.sh | sh`,
 * `irm https://<server>/doctor.ps1 | iex`). They are the very files agent/scripts/doctor.sh and doctor.ps1, bundled as text
 * at build time (wrangler.toml [[rules]]): there is no second copy to keep in step. Unlike the installers they hold nothing
 * that differs per server, so the bytes are served unchanged.
 */
export function doctorShell(): Response {
  return new Response(doctorSh, { headers: { "content-type": "text/x-shellscript; charset=utf-8", "cache-control": "no-cache" } });
}

export function doctorPowerShell(): Response {
  return new Response(doctorPs1, { headers: { "content-type": "text/plain; charset=utf-8", "cache-control": "no-cache" } });
}
