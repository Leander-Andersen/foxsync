// Whether "Report a problem" is open, and the error it was opened beside (design section 122). Kept apart from the
// window itself so that every error message can offer it without pulling the window in.
export interface ShownError {
  text: string;
  code?: string;
  /** when the message was on the screen */
  at: string;
}
export type ReportAsk = { error?: ShownError } | null;

let ask: ReportAsk = null;
const subs = new Set<(a: ReportAsk) => void>();

export function openReport(error?: ShownError): void {
  ask = { error };
  subs.forEach((f) => f(ask));
}
export function closeReport(): void {
  ask = null;
  subs.forEach((f) => f(ask));
}
export function subscribeReport(f: (a: ReportAsk) => void): () => void {
  subs.add(f);
  f(ask);
  return () => void subs.delete(f);
}
