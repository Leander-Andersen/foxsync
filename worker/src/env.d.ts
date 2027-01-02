// Global binding types (also what `cloudflare:workers` / `cloudflare:test` env uses).
declare namespace Cloudflare {
  interface Env {
    DB: D1Database;
    /** Optional: the diagnostics module's own database (src/diag/). Without it nothing is asked, shown or stored. */
    DIAG_DB?: D1Database;
    BLOBS: R2Bucket;
    PROFILE_DO: DurableObjectNamespace<import("./do").ProfileDO>;
    ASSETS: Fetcher;
    ACCESS_TEAM_DOMAIN: string;
    ACCESS_AUD: string;
    DEV_BYPASS_ACCESS: string;
    /** "full" or "off": what the privacy page says about request logs (privacyData.ts). */
    REQUEST_LOGS?: string;
    /** Tests and local runs: how long usage counts are collected before they are written (meter.ts). */
    METER_DELAY_MS?: string;
    /** Second, independent guard of the dev bypass (see devBypassEnabled). Only ever set by local test setups. */
    DEV_BYPASS_LOCAL_ONLY?: string;
    /** Local test servers only: lets POST /app/api/profiles/:pid/layers/:layer/head move a head (see HEAD_MOVE_CONFIRM). Never set in a deployment. */
    ALLOW_HEAD_MOVE?: string;
    /** Local test servers only: where the smtp2go sender posts instead (see sendUrl in mailApi.ts). Never set in a deployment. */
    MAIL_API_TEST_URL?: string;
    /** Optional owner-set override of the release verification key (PEM or bare base64 SPKI). Normally unset: the bundled agent/internal/release/pubkey.pem is used. */
    RELEASE_PUBKEY?: string;
    /** Optional override of policy/default.json.sig (base64 ed25519 signature over the served policy bytes); used by the local e2e runs. */
    POLICY_SIG?: string;
    /** Optional secret: salt for the enrollment IP hash. When unset a random salt generated once is kept in D1 (server_secrets). */
    IP_HASH_SALT?: string;
    /** Secret (wrangler secret put BOOTSTRAP_ADMINS): comma separated admin emails. Never in wrangler.toml. */
    BOOTSTRAP_ADMINS?: string;
    /** Secret (wrangler secret put SETTINGS_KEY): 32 random bytes in base64, for stored secrets (secretbox.ts). Optional. */
    SETTINGS_KEY?: string;
    /** Secrets of the login list (accessList.ts, docs/DEPLOY.md): a token that may edit Zero Trust, the account and the list. Optional. */
    CF_LIST_TOKEN?: string;
    CF_ACCOUNT_ID?: string;
    CF_LIST_ID?: string;
    /** Local test servers only (ignored where Access protects the site): a made-up Cloudflare on 127.0.0.1. */
    CF_API_BASE?: string;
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

declare module "*.sig" {
  const text: string;
  export default text;
}

declare module "*.sh" {
  const text: string;
  export default text;
}

declare module "*.ps1" {
  const text: string;
  export default text;
}
