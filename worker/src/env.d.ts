// Global binding types (also what `cloudflare:workers` / `cloudflare:test` env uses).
declare namespace Cloudflare {
  interface Env {
    DB: D1Database;
    BLOBS: R2Bucket;
    PROFILE_DO: DurableObjectNamespace<import("./do").ProfileDO>;
    ASSETS: Fetcher;
    ACCESS_TEAM_DOMAIN: string;
    ACCESS_AUD: string;
    DEV_BYPASS_ACCESS: string;
    /** TEMPORARY diagnostics channel (src/diag.ts): "true" switches POST /api/diag on, anything else gives 404. */
    DIAG_ENABLED?: string;
    /** Optional owner-set override of the release verification key (PEM or bare base64 SPKI). Normally unset: the bundled agent/internal/release/pubkey.pem is used. */
    RELEASE_PUBKEY?: string;
    /** Optional secret: salt for the enrollment IP hash. When unset a random salt generated once is kept in D1 (server_secrets). */
    IP_HASH_SALT?: string;
    /** Secret (wrangler secret put BOOTSTRAP_ADMINS): comma separated admin emails. Never in wrangler.toml. */
    BOOTSTRAP_ADMINS?: string;
  }
}
type Env = Cloudflare.Env;

declare module "*.pem" {
  const text: string;
  export default text;
}

declare module "*.sql" {
  const text: string;
  export default text;
}
