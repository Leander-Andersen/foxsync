import type { AccountInfo, DeviceCtx, UserCtx } from "../auth";

export type Params = Record<string, string>;
/**
 * public:  no auth (rate limited or signed content)
 * device:  bearer token -> device -> account
 * session: Access JWT, any identity (also people without an account)
 * user:    Access JWT + an enabled account
 * admin:   Access JWT + global admin
 */
export interface Route {
  method: string;
  parts: string[];
  scope: "public" | "device" | "session" | "user" | "admin";
  handler: (c: Ctx) => Promise<Response>;
}
export interface Ctx {
  req: Request;
  env: Env;
  url: URL;
  p: Params;
  dev: DeviceCtx;
  /** to go on working after the answer */
  ctx?: ExecutionContext;
  user: UserCtx;
  acc: AccountInfo;
}
export type Add = (method: string, pattern: string, scope: Route["scope"], handler: Route["handler"]) => void;

/** Where the website's administration routes live. */
export const A = "/app/api/admin";
