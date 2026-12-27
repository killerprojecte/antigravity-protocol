import { toast } from "sonner";

export interface Session {
  authenticated: boolean;
  local: boolean;
}
export interface Account {
  id: string;
  email?: string;
  name?: string;
  track: string;
  default: boolean;
  unified?: boolean;
  user_tier?: string;
  entitlement_user_tier?: string;
}
export interface WindowUsage {
  pool: string;
  window: string;
  bucket_id: string;
  display_name: string;
  used_percent: number | null;
  confirmed_percent?: number;
  conflict?: boolean;
  reset_time?: string;
  used_usd: number | null;
  limit_usd: number | null;
  base_usd?: number;
  refill_usd?: number;
  refill_percent?: number;
  remaining_usd?: number;
  tokens?: number | null;
  missing?: number;
  estimated: boolean;
  remaining_amount?: string;
  disabled?: boolean;
}
export interface Quota {
  account_id: string;
  stale?: boolean;
  fetched_at?: string;
  error?: string;
  windows?: WindowUsage[];
  description?: string;
  groups?: {
    display_name: string;
    description?: string;
    buckets: {
      id: string;
      description?: string;
      window: string;
      display_name: string;
      reset_time?: string;
      remaining_percent?: number;
      remaining_fraction?: number;
      remaining_amount?: string;
      disabled?: boolean;
    }[];
  }[];
}
export interface Metrics {
  requests: number;
  input: number;
  output: number;
  read: number;
  write: number | null;
  reasoning: number;
  cost: number;
  missing: number;
}
export interface Usage {
  total: Metrics;
  points: (Metrics & { at: number })[];
  models: (Metrics & { model: string; pool: string })[];
}
export async function api<T>(
  path: string,
  options: RequestInit = {},
): Promise<T> {
  const headers = new Headers(options.headers);
  headers.set("X-Agp-Admin", "1");
  if (options.body) headers.set("Content-Type", "application/json");
  const res = await fetch("/admin" + path, {
    ...options,
    headers,
    credentials: "same-origin",
    cache: "no-store",
    redirect: "error",
  });
  if (res.status === 401 && path !== "/session")
    window.dispatchEvent(new Event("session-expired"));
  if (!res.ok) {
    const body = await res.json().catch(() => null);
    throw new Error(body?.error?.message || `请求失败 (${res.status})`);
  }
  return res.status === 204 ? (undefined as T) : res.json();
}
export function report(error: unknown) {
  if (error instanceof DOMException && error.name === "AbortError") return;
  toast.error(error instanceof Error ? error.message : "请求失败");
}
export function tokens(n?: number | null) {
  if (n == null) return "—";
  let i = 1;
  while (i < 4 && n >= 999950 * 1000 ** (i - 1)) i++;
  const v = n / 1000 ** i;
  return (
    (v > 0 && v < 0.01 ? "<0.01" : v.toFixed(v >= 100 ? 1 : 2)) + " KMBT"[i]
  );
}
export function money(value: number | null | undefined) {
  if (value == null) return "—";
  return new Intl.NumberFormat("en-US", {
    style: "currency",
    currency: "USD",
    maximumFractionDigits: value > 0 && value < 0.01 ? 6 : 2,
  }).format(value);
}
export const accountName = (a: Account) => a.email || a.name || a.id;
