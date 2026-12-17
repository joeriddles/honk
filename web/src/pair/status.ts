export type PairStatus = {
  account: boolean;
  pagesUrl: string;
  state: "idle" | "waiting" | "done" | "expired";
  expires?: number; // Unix milliseconds
  name?: string;
};

export async function fetchStatus(): Promise<PairStatus> {
  const r = await fetch("/api/pair/status");
  if (!r.ok) throw new Error(`honk answered ${r.status}`);
  return r.json();
}

// newCode asks honk for a new pairing code. Honk cancels the one before.
export async function newCode(): Promise<{ code: string; expires: number }> {
  const r = await fetch("/api/pair", { method: "POST" });
  if (!r.ok) throw new Error((await r.text()).trim() || `honk answered ${r.status}`);
  return r.json();
}

// countdown gives the time left as "1:05".
export function countdown(ms: number): string {
  const s = Math.max(0, Math.ceil(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}
