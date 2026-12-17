// The PR list, as the Mac sends it (phonelist.go) and as the page shows it.
// The rows have the fields of the menubar rows, and the page groups them as
// the menu does (menuLines in tray.go).
import { short } from "../age.ts";

export type Kind =
  | "review"
  | "re-review"
  | "mention"
  | "team review"
  | "fix conflict"
  | "fix tests"
  | "respond"
  | "merge";

// kinds matches kindIcon in rules.go and testdata/kinds.json. A row from a
// push has no icon, so the page takes it from here.
export const kinds: Record<Kind, { icon: string; incoming: boolean }> = {
  review: { icon: "👀", incoming: true },
  "re-review": { icon: "🔁", incoming: true },
  mention: { icon: "💬", incoming: true },
  "team review": { icon: "👥", incoming: true },
  "fix conflict": { icon: "⚔️", incoming: false },
  "fix tests": { icon: "🪳", incoming: false },
  respond: { icon: "🪚", incoming: false },
  merge: { icon: "✅", incoming: false },
};

export type ListPR = {
  repo: string;
  number: number;
  title: string;
  url: string;
  kind: string;
  icon?: string;
  incoming?: boolean;
  approved?: boolean;
  slow?: boolean;
  since?: number; // Unix seconds
  stack?: { number: number; position: number; size: number };
};

export type ListSnapshot = {
  v: number;
  at: number; // Unix seconds
  count: number;
  group_by_repo: boolean;
  prs: ListPR[];
  merged?: boolean; // the worker made it from pushes, not the Mac from a poll
};

const GITHUB = "https://github.com/";

// safeURL gives the URL for a link, or undefined when it is not on GitHub.
export const safeURL = (u: unknown): string | undefined => (typeof u === "string" && u.startsWith(GITHUB) ? u : undefined);

const isKind = (k: string): k is Kind => Object.hasOwn(kinds, k);

function readRow(r: unknown): ListPR | undefined {
  if (typeof r !== "object" || r === null) return;
  const o = r as Record<string, unknown>;
  if (typeof o.repo !== "string" || !Number.isInteger(o.number) || typeof o.title !== "string" || typeof o.kind !== "string") return;
  const url = safeURL(o.url);
  if (!url) return;
  const row: ListPR = { repo: o.repo, number: o.number as number, title: o.title, url, kind: o.kind };
  if (typeof o.icon === "string") row.icon = o.icon;
  if (typeof o.incoming === "boolean") row.incoming = o.incoming;
  if (o.approved === true) row.approved = true;
  if (o.slow === true) row.slow = true;
  if (Number.isInteger(o.since) && (o.since as number) > 0) row.since = o.since as number;
  const s = o.stack as Record<string, unknown> | undefined;
  if (s && Number.isInteger(s.number) && Number.isInteger(s.position) && Number.isInteger(s.size) && (s.number as number) !== 0) {
    row.stack = { number: s.number as number, position: s.position as number, size: s.size as number };
  }
  return row;
}

// readSnapshot checks the body of a list message. It drops a row that is
// bad or has a URL that is not on GitHub.
export function readSnapshot(body: unknown, keepMerged = false): ListSnapshot {
  if (typeof body !== "object" || body === null) throw new Error("bad list");
  const o = body as Record<string, unknown>;
  if (o.v !== 1 || !Number.isInteger(o.at) || !Number.isInteger(o.count) || !Array.isArray(o.prs)) throw new Error("bad list");
  const s: ListSnapshot = {
    v: 1,
    at: o.at as number,
    count: o.count as number,
    group_by_repo: o.group_by_repo === true,
    prs: o.prs.map(readRow).filter((r): r is ListPR => !!r),
  };
  // Only the cache may say merged. A message from the network may not.
  if (keepMerged && o.merged === true) s.merged = true;
  return s;
}

// A cache that the worker wrote may hold rows from a push, so the page
// reads it with the same checks.
export function readCache(raw: unknown): ListSnapshot | undefined {
  try {
    return readSnapshot(raw, true);
  } catch {
    return undefined;
  }
}

// isNewer says if a list from the Mac may replace the cache. An old message
// that someone replays cannot bring back an old list. A cache that the worker
// merged from pushes always gives way, whatever its time.
export const isNewer = (next: ListSnapshot, cached: ListSnapshot | undefined): boolean =>
  !cached || cached.merged === true || next.at >= cached.at;

const incoming = (r: ListPR): boolean => r.incoming ?? (isKind(r.kind) ? kinds[r.kind].incoming : false);
const icon = (r: ListPR): string => r.icon ?? (isKind(r.kind) ? kinds[r.kind].icon : "•");

export const shortRepo = (repo: string): string => repo.split("/").pop() ?? repo;

export type Line =
  | { t: "section"; title: string }
  | { t: "repo"; title: string }
  | { t: "stack"; title: string; indent: boolean }
  | { t: "pr"; row: ListPR; icon: string; label: string; place: string; marks: string; age?: string; indent: number };

const stackKey = (r: ListPR) => (r.stack ? `${r.repo}#${r.stack.number}` : "");

// groupRepos splits rows into one group for each repo, in the order of the
// first PR of each repo.
function groupRepos(rows: ListPR[]): ListPR[][] {
  const groups: ListPR[][] = [];
  const at = new Map<string, number>();
  for (const r of rows) {
    let i = at.get(r.repo);
    if (i === undefined) {
      i = groups.length;
      at.set(r.repo, i);
      groups.push([]);
    }
    groups[i].push(r);
  }
  return groups;
}

function prLines(rows: ListPR[], now: number, showRepo: boolean, indent: number): Line[] {
  const out: Line[] = [];
  rows.forEach((r, i) => {
    const k = stackKey(r);
    if (k && (i === 0 || stackKey(rows[i - 1]) !== k)) {
      const head = showRepo ? `${shortRepo(r.repo)} stack` : "stack";
      out.push({ t: "stack", title: `📚 ${head} · ${r.stack!.size} PRs`, indent: indent > 0 });
    }
    const place = `${showRepo ? shortRepo(r.repo) : ""}#${r.number}${r.stack ? ` (${r.stack.position}/${r.stack.size})` : ""}`;
    const marks = [r.approved && r.kind !== "merge" ? "✅" : "", r.slow ? "🐢" : ""].filter(Boolean).join(" ");
    out.push({
      t: "pr",
      row: r,
      icon: icon(r),
      label: r.kind,
      place,
      marks,
      age: r.since ? short(now - r.since * 1000) : undefined,
      indent: indent + (r.stack ? 1 : 0),
    });
  });
  return out;
}

// listLines gives the rows of the page, as menuLines gives the rows of the
// menu. With group_by_repo, each section puts the PRs of one repo under a
// repo header, and the rows drop the repo name.
export function listLines(s: ListSnapshot, now: number): Line[] {
  const lines: Line[] = [];
  const section = (name: string, rows: ListPR[]) => {
    if (rows.length === 0) return;
    lines.push({ t: "section", title: `${name} (${rows.length})` });
    if (!s.group_by_repo) {
      lines.push(...prLines(rows, now, true, 0));
      return;
    }
    for (const g of groupRepos(rows)) {
      lines.push({ t: "repo", title: `📁 ${shortRepo(g[0].repo)} · ${g.length} ${g.length > 1 ? "PRs" : "PR"}` });
      lines.push(...prLines(g, now, false, 1));
    }
  };
  section("Waiting on you", s.prs.filter(incoming));
  section("Your PRs", s.prs.filter((r) => !incoming(r)));
  return lines;
}

// updatedText says when the snapshot was made, such as "5m ago".
export function updatedText(at: number, now: number): string {
  const ms = now - at * 1000;
  return ms < 60_000 ? "just now" : `${short(ms)} ago`;
}

type Badge = { setAppBadge?: (n: number) => Promise<void>; clearAppBadge?: () => Promise<void> };

// setBadge puts the count on the app icon. Browsers without the API ignore it.
export async function setBadge(count: number, nav: Badge = navigator as Badge): Promise<void> {
  try {
    if (count > 0) await nav.setAppBadge?.(count);
    else await nav.clearAppBadge?.();
  } catch {
    // A badge is a nicety, so a refusal does not matter.
  }
}
