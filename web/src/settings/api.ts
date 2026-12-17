// The settings as honk keeps them in config.json.
export type Settings = {
  poll_minutes: number;
  remind_minutes: number; // 0 turns reminders off
  remind_days: number[]; // 0 is Sunday, 6 is Saturday
  work_start: number; // 0-23
  work_end: number; // 1-24
  stale_days: number; // 0 keeps all PRs
  team_honk: boolean;
  exclude_orgs: string[];
  auto_update: boolean;
  group_by_repo: boolean;
  nats_url: string;
};

export type Phone = {
  id: string;
  name: string;
  pairedAt: string;
  needsRepair?: boolean;
};

export type SettingsView = {
  settings: Settings;
  orgs: string[];
  phones: Phone[];
  login?: boolean; // missing when this OS has no start at login
  version: string;
  updates: boolean;
};

async function answer<T>(r: Response): Promise<T> {
  if (!r.ok) throw new Error((await r.text()).trim() || `honk answered ${r.status}`);
  return r.json();
}

const json = (method: string, body: unknown): RequestInit => ({
  method,
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify(body),
});

export const fetchSettings = async (): Promise<SettingsView> => answer(await fetch("/api/settings"));

// patchSettings changes only the fields in patch.
export const patchSettings = async (patch: Partial<Settings>): Promise<SettingsView> =>
  answer(await fetch("/api/settings", json("PATCH", patch)));

export const setLogin = async (on: boolean): Promise<SettingsView> =>
  answer(await fetch("/api/settings/login", json("PUT", { on })));

export const unpair = async (id: string): Promise<SettingsView> =>
  answer(await fetch(`/api/phones/${encodeURIComponent(id)}`, { method: "DELETE" }));

// openPage asks honk to open one of its pages in the browser.
export const openPage = async (page: "nats" | "pair"): Promise<void> => {
  await answer(await fetch("/api/open", json("POST", { page })));
};

// checkUpdate gives the newer version that honk got, or "" when honk is the latest.
export const checkUpdate = async (): Promise<string> =>
  (await answer<{ next: string }>(await fetch("/api/update/check", { method: "POST" }))).next;
