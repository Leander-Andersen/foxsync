/** What every admin call needs; backend.ts hands it in, so these files do not depend on it. */
export interface Call {
  get<T>(url: string): Promise<T>;
  http<T>(method: string, url: string, body?: unknown): Promise<T>;
}

/** relative to <origin>/app/ */
export const A = "api/admin/";
export const enc = encodeURIComponent;
