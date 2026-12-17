import gooseIcon from "../honk.svg";
import { useCallback, useEffect, useState, type MouseEvent, type ReactNode } from "react";
import { checkUpdate, fetchSettings, openPage, patchSettings, setLogin, unpair, type Settings, type SettingsView } from "./api.ts";
import {
  daySummary,
  days,
  endHours,
  pollChoices,
  remindChoices,
  sameOrg,
  staleChoices,
  startHours,
  toggle,
  withValue,
  type Choice,
} from "./choices.ts";
import { fetchNats, type NatsStatus } from "../nats/api.ts";

const msg = (e: unknown) => String(e instanceof Error ? e.message : e);

// honk opens the page in its own window with ?window. That window shows
// only the settings, so the page leaves out the tabs to the other pages.
const inWindow = new URLSearchParams(location.search).has("window");

type Saved = "" | "saving" | "saved";

export default function SettingsApp() {
  const [view, setView] = useState<SettingsView | null>(null);
  const [nats, setNats] = useState<NatsStatus | null>(null);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState<Saved>("");

  const load = useCallback(() => {
    fetchSettings()
      .then(setView)
      .catch((e) => setError(msg(e)));
    fetchNats()
      .then(setNats)
      .catch(() => setNats(null));
  }, []);

  // A phone can pair in another tab, so the page loads again when it shows.
  useEffect(() => {
    load();
    const onShow = () => document.visibilityState === "visible" && load();
    document.addEventListener("visibilitychange", onShow);
    return () => document.removeEventListener("visibilitychange", onShow);
  }, [load]);

  useEffect(() => {
    if (saved !== "saved") return;
    const id = setTimeout(() => setSaved(""), 1500);
    return () => clearTimeout(id);
  }, [saved]);

  // save shows the change at once, then shows what honk saved. On a fault
  // it shows the fault and loads the settings again.
  const save = async (fn: () => Promise<SettingsView>, guess?: Partial<Settings>) => {
    if (guess && view) setView({ ...view, settings: { ...view.settings, ...guess } });
    setError("");
    setSaved("saving");
    try {
      setView(await fn());
      setSaved("saved");
    } catch (e) {
      setError(msg(e));
      setSaved("");
      load();
    }
  };
  const change = (patch: Partial<Settings>) => save(() => patchSettings(patch), patch);

  return (
    <div className="app">
      <header className="top">
        <h1><img src={gooseIcon} alt="" style={{ width: "1.25em", verticalAlign: "-.25em" }} /> honk</h1>
        {!inWindow && (
          <nav className="tabs">
            <a className="tab" href="/">
              Inbox
            </a>
            <a className="tab" href="/graph">
              Graph
            </a>
            <a className="tab on" href="/settings">
              Settings
            </a>
          </nav>
        )}
        <span className={`saved is-${saved}`} aria-live="polite">
          {saved === "saving" ? "Saving…" : saved === "saved" ? "Saved" : ""}
        </span>
      </header>
      {error && <p className="error">{error}</p>}
      {!view && !error && <p className="settings-loading">Loading…</p>}
      {view && <Form view={view} nats={nats} change={change} save={save} />}
    </div>
  );
}

type FormProps = {
  view: SettingsView;
  nats: NatsStatus | null;
  change: (patch: Partial<Settings>) => void;
  save: (fn: () => Promise<SettingsView>, guess?: Partial<Settings>) => void;
};

function Form({ view, nats, change, save }: FormProps) {
  const s = view.settings;
  const reminders = s.remind_minutes > 0;
  return (
    <main className="settings">
      <Group title="GitHub">
        <Row label="Check GitHub every">
          <Select label="Check GitHub every" choices={withValue(pollChoices, s.poll_minutes, "minutes")} value={s.poll_minutes} onChange={(v) => change({ poll_minutes: v })} />
        </Row>
        <Row label="Skip PRs idle for" note="honk does not list a PR with no activity for this long.">
          <Select label="Skip PRs idle for" choices={withValue(staleChoices, s.stale_days, "days")} value={s.stale_days} onChange={(v) => change({ stale_days: v })} />
        </Row>
        <Row label="Honk for team reviews" note="A review request to a team you are on honks, as a request to you does.">
          <Switch label="Honk for team reviews" on={s.team_honk} onChange={(on) => change({ team_honk: on })} />
        </Row>
      </Group>

      <Group title="Orgs" note="honk checks the PRs in the orgs that are on. The list shows each org that honk saw since it started.">
        {view.orgs.length === 0 && <p className="setting-empty">No orgs yet. honk lists them after its first check of GitHub.</p>}
        {view.orgs.map((org) => (
          <Row key={org} label={org}>
            <Switch
              label={`Check ${org}`}
              on={!s.exclude_orgs.some((o) => sameOrg(o, org))}
              onChange={() => change({ exclude_orgs: toggle(s.exclude_orgs, org, sameOrg) })}
            />
          </Row>
        ))}
      </Group>

      <Group title="Reminders" note="While a PR waits on you, honk reminds you again in your work hours.">
        <Row label="Remind me every">
          <Select label="Remind me every" choices={withValue(remindChoices, s.remind_minutes, "minutes")} value={s.remind_minutes} onChange={(v) => change({ remind_minutes: v })} />
        </Row>
        <Row label="Remind on" note={daySummary(s.remind_days)} off={!reminders}>
          <div className="days" role="group" aria-label="Days to remind">
            {days.map((d) => (
              <button
                key={d.value}
                className={s.remind_days.includes(d.value) ? "day on" : "day"}
                aria-pressed={s.remind_days.includes(d.value)}
                title={d.label}
                disabled={!reminders}
                onClick={() => change({ remind_days: toggle(s.remind_days, d.value) })}
              >
                {d.label.slice(0, 2)}
              </button>
            ))}
          </div>
        </Row>
        <Row label="Work hours" off={!reminders}>
          <div className="hours">
            <Select choices={startHours(s.work_end)} value={s.work_start} disabled={!reminders} onChange={(v) => change({ work_start: v })} label="Start" />
            <span>to</span>
            <Select choices={endHours(s.work_start)} value={s.work_end} disabled={!reminders} onChange={(v) => change({ work_end: v })} label="End" />
          </div>
        </Row>
      </Group>

      <Group title="Menu">
        <Row label="Group PRs by repo" note="The menu puts the PRs of each repo under a header.">
          <Switch label="Group PRs by repo" on={s.group_by_repo} onChange={(on) => change({ group_by_repo: on })} />
        </Row>
      </Group>

      <Group title="Phones" note="honk sends each honk to your paired phones over NATS.">
        <Row label="NATS" note={natsNote(nats)}>
          <PageLink page="nats">{nats?.user ? "Change…" : "Set up…"}</PageLink>
        </Row>
        {view.phones.map((p) => (
          <Row key={p.id} label={p.name || "Phone"} note={phoneNote(p.pairedAt, p.needsRepair)} bad={p.needsRepair}>
            <button className="button" onClick={() => save(() => unpair(p.id))}>
              Unpair
            </button>
          </Row>
        ))}
        <Row label={view.phones.length === 0 ? "No phones are paired" : "Pair another phone"}>
          {nats?.user ? (
            <PageLink page="pair">Pair a phone…</PageLink>
          ) : (
            <span className="setting-note">Set up NATS first</span>
          )}
        </Row>
      </Group>

      <Group title="App">
        {view.login !== undefined && (
          <Row label="Start at login">
            <Switch label="Start at login" on={view.login} onChange={(on) => save(() => setLogin(on))} />
          </Row>
        )}
        {view.updates && (
          <Row label="Update automatically" note="honk downloads each new release and installs it when you restart.">
            <Switch label="Update automatically" on={s.auto_update} onChange={(on) => change({ auto_update: on })} />
          </Row>
        )}
        <Update version={view.version} updates={view.updates} />
      </Group>
    </main>
  );
}

function Update({ version, updates }: { version: string; updates: boolean }) {
  const [state, setState] = useState<"" | "checking" | "latest" | "error">("");
  const [next, setNext] = useState("");
  const [why, setWhy] = useState("");
  const run = async () => {
    setState("checking");
    try {
      const v = await checkUpdate();
      setNext(v);
      setState(v ? "" : "latest");
    } catch (e) {
      setWhy(msg(e));
      setState("error");
    }
  };
  let note = updates ? "" : "A dev build does not update.";
  if (state === "latest") note = "This is the latest version.";
  if (state === "error") note = `honk cannot check for updates: ${why}`;
  if (next) note = `honk ${next.replace(/^v/, "")} is ready. Click Restart to update in the menu.`;
  return (
    <Row label={`honk ${version}`} note={note} bad={state === "error"}>
      {updates && (
        <button className="button" onClick={run} disabled={state === "checking"}>
          {state === "checking" ? "Checking…" : "Check for updates"}
        </button>
      )}
    </Row>
  );
}

function natsNote(n: NatsStatus | null): string {
  if (!n) return "honk cannot read the NATS settings.";
  if (!n.user) return "honk has no NATS creds. A phone cannot pair without them.";
  return `User ${n.user} on ${n.url}. The link is ${n.connected ? "open" : "closed"}.`;
}

function phoneNote(pairedAt: string, needsRepair?: boolean): string {
  const when = new Date(pairedAt).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
  return needsRepair ? `Paired ${when}. It needs a new pairing.` : `Paired ${when}`;
}

function Group({ title, note, children }: { title: string; note?: string; children: ReactNode }) {
  return (
    <section className="group">
      <h2>{title}</h2>
      {note && <p className="group-note">{note}</p>}
      <div className="card">{children}</div>
    </section>
  );
}

function Row({ label, note, off, bad, children }: { label: string; note?: string; off?: boolean; bad?: boolean; children: ReactNode }) {
  return (
    <div className={off ? "setting off" : "setting"}>
      <div className="setting-text">
        <div className="setting-label">{label}</div>
        {note && <div className={bad ? "setting-note bad" : "setting-note"}>{note}</div>}
      </div>
      <div className="setting-control">{children}</div>
    </div>
  );
}

function Select({ choices, value, onChange, disabled, label }: { choices: Choice[]; value: number; onChange: (v: number) => void; disabled?: boolean; label?: string }) {
  return (
    <select value={value} disabled={disabled} aria-label={label} onChange={(e) => onChange(Number(e.target.value))}>
      {choices.map((c) => (
        <option key={c.value} value={c.value}>
          {c.label}
        </option>
      ))}
    </select>
  );
}

function Switch({ label, on, onChange }: { label: string; on: boolean; onChange: (on: boolean) => void }) {
  return (
    <button className={on ? "switch on" : "switch"} role="switch" aria-checked={on} aria-label={label} onClick={() => onChange(!on)}>
      <span className="knob" />
    </button>
  );
}

// PageLink opens another honk page. In the settings window, honk opens it in
// the browser, so the window keeps the settings.
function PageLink({ page, children }: { page: "nats" | "pair"; children: ReactNode }) {
  const open = (e: MouseEvent) => {
    if (!inWindow) return;
    e.preventDefault();
    openPage(page).catch(() => (location.href = `/${page}`));
  };
  return (
    <a className="button" href={`/${page}`} onClick={open}>
      {children}
    </a>
  );
}
