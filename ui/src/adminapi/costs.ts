import { A, enc, type Call } from "./http";

// ---- what the server costs (admin, DESIGN section 121) ----
export const COST_PERIODS = ["month", "last30", "projected"] as const;
export type CostPeriod = (typeof COST_PERIODS)[number];
export type CostPart = "requests" | "database" | "files" | "objects" | "logs" | "mail" | "plan";

export interface CostBrief {
  total: number;
  parts: Partial<Record<CostPart, number>>;
}
export interface CostPrice {
  id: string;
  part: CostPart;
  name: string;
  unit: string;
  per: number;
  list: number;
  price: number;
  changed: boolean;
  how: "measured" | "estimated" | "fixed";
  link: string;
  note?: string;
}
export interface CostAbout {
  now: number;
  since: number;
  tenant: string;
  currency: { code: string; rate: number } | null;
  list_date: string;
  part_names: Record<CostPart, string>;
  prices: CostPrice[];
  assumptions: { id: string; name: string; default: number; value: number; changed: boolean }[];
  logs: boolean;
}
export interface Costs extends CostAbout {
  periods: Record<CostPeriod, { total: number; shared: CostBrief; average: number; heaviest_tenth: number }>;
  accounts: ({ id: string; name: string } & Record<CostPeriod, CostBrief>)[];
  /** rows written by the counting itself, of all shared rows written, in the last 30 days */
  counting: { rows: number; of_rows: number };
}
export interface CostDetail extends CostAbout {
  account: { id: string; name: string };
  periods: Record<CostPeriod, CostBrief & { lines: { id: string; qty: number; usd: number }[] }>;
}
export interface CostChange {
  prices?: Record<string, number | null>;
  assumptions?: Record<string, number | null>;
  currency?: { code: string; rate: number } | null;
}

export interface CostsApi {
  costs(): Promise<Costs>;
  costsOf(id: string): Promise<CostDetail>;
  setPrices(change: CostChange): Promise<Costs>;
}

export function costsApi({ get, http }: Call): CostsApi {
  return {
    costs: () => get(A + "costs"),
    costsOf: (id) => get(A + `costs/${enc(id)}`),
    setPrices: (change) => http("PUT", A + "costs/prices", change),
  };
}
