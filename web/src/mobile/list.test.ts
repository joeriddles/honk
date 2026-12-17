import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { isNewer, kinds, listLines, readCache, readSnapshot, safeURL, setBadge, updatedText, type ListPR, type ListSnapshot } from "./list.ts";

const url = (n: number, repo = "acme/app") => `https://github.com/${repo}/pull/${n}`;
const pr = (n: number, extra: Partial<ListPR> = {}): ListPR => ({
  repo: "acme/app",
  number: n,
  title: `PR ${n}`,
  url: url(n),
  kind: "review",
  incoming: true,
  ...extra,
});
const snap = (prs: ListPR[], by = false): ListSnapshot => ({ v: 1, at: 1000, count: prs.length, group_by_repo: by, prs });
const now = 1000 * 1000 + 4 * 24 * 3600 * 1000;

test("kinds match the shared vector with the Go side", () => {
  const v = JSON.parse(readFileSync(new URL("../../../testdata/kinds.json", import.meta.url), "utf8"));
  assert.deepEqual(kinds, v);
});

test("safeURL takes only GitHub URLs", () => {
  assert.equal(safeURL(url(1)), url(1));
  for (const bad of ["https://github.com.evil.invalid/x", "http://github.com/x", "javascript:alert(1)", "", 3, undefined]) {
    assert.equal(safeURL(bad), undefined, String(bad));
  }
});

test("readSnapshot drops rows with a bad URL or shape", () => {
  const s = readSnapshot({
    v: 1,
    at: 5,
    count: 9,
    group_by_repo: true,
    prs: [pr(1), { ...pr(2), url: "https://evil.invalid/x" }, { ...pr(3), number: "3" }, null, pr(4)],
  });
  assert.deepEqual(s.prs.map((r) => r.number), [1, 4]);
  assert.equal(s.count, 9);
  assert.equal(s.group_by_repo, true);
});

test("readSnapshot refuses a body that is not a list", () => {
  assert.throws(() => readSnapshot(null));
  assert.throws(() => readSnapshot({ v: 2, at: 1, count: 0, prs: [] }));
  assert.throws(() => readSnapshot({ v: 1, at: 1, count: 0 }));
  assert.equal(readCache("junk"), undefined);
});

test("a flat list has two sections, with the repo in each row", () => {
  const lines = listLines(snap([pr(1), pr(2, { kind: "merge", incoming: false }), pr(3)]), now);
  assert.deepEqual(
    lines.map((l) => (l.t === "pr" ? `pr ${l.row.number}` : l.t === "section" ? l.title : l.t)),
    ["Waiting on you (2)", "pr 1", "pr 3", "Your PRs (1)", "pr 2"],
  );
  const first = lines[1];
  assert.ok(first.t === "pr");
  assert.equal(first.place, "app#1");
  assert.equal(first.icon, "👀");
});

test("with group_by_repo, repos head the rows in order of first PR, and rows drop the repo", () => {
  const rows = [pr(1, { repo: "acme/b", url: url(1, "acme/b") }), pr(2), pr(3, { repo: "acme/b", url: url(3, "acme/b") })];
  const lines = listLines(snap(rows, true), now);
  assert.deepEqual(
    lines.map((l) => (l.t === "pr" ? `pr ${l.row.number}` : l.t === "section" || l.t === "repo" ? l.title : l.t)),
    ["Waiting on you (3)", "📁 b · 2 PRs", "pr 1", "pr 3", "📁 app · 1 PR", "pr 2"],
  );
  const r = lines[2];
  assert.ok(r.t === "pr");
  assert.equal(r.place, "#1");
  assert.equal(r.indent, 1);
});

test("a stack gets one header and its rows show their place", () => {
  const st = (position: number) => ({ number: 3, position, size: 2 });
  const lines = listLines(snap([pr(1, { stack: st(1) }), pr(2, { stack: st(2) })]), now);
  const heads = lines.filter((l) => l.t === "stack");
  assert.equal(heads.length, 1);
  assert.equal(heads[0].t === "stack" && heads[0].title, "📚 app stack · 2 PRs");
  const second = lines[3];
  assert.ok(second.t === "pr");
  assert.equal(second.place, "app#2 (2/2)");
  assert.equal(second.indent, 1);
});

test("marks show an approved PR and a slow one, with the age", () => {
  const lines = listLines(snap([pr(1, { kind: "respond", incoming: false, approved: true, slow: true, since: 1000 })]), now);
  const r = lines[1];
  assert.ok(r.t === "pr");
  assert.equal(r.marks, "✅ 🐢");
  assert.equal(r.age, "4d");
  const merge = listLines(snap([pr(2, { kind: "merge", incoming: false, approved: true })]), now)[1];
  assert.ok(merge.t === "pr");
  assert.equal(merge.marks, "");
});

test("a row from a push has no icon, so the page takes it from the kind", () => {
  const raw = { repo: "acme/app", number: 5, title: "T", url: url(5), kind: "fix tests" };
  const lines = listLines(snap([raw]), now);
  assert.deepEqual(lines.map((l) => l.t), ["section", "pr"]);
  assert.equal(lines[0].t === "section" && lines[0].title, "Your PRs (1)");
  const r = lines[1];
  assert.ok(r.t === "pr");
  assert.equal(r.icon, "🪳");
});

test("an empty list has no lines", () => {
  assert.deepEqual(listLines(snap([]), now), []);
});

test("an older message does not replace the cache", () => {
  const a = { ...snap([]), at: 10 };
  assert.equal(isNewer({ ...a, at: 9 }, a), false);
  assert.equal(isNewer({ ...a, at: 10 }, a), true);
  assert.equal(isNewer(a, undefined), true);
  // A live list replaces a merged cache, even when the cache has a later time.
  assert.equal(isNewer({ ...a, at: 5 }, { ...a, at: 99, merged: true }), true);
});

test("readCache keeps merged, and a network list cannot claim it", () => {
  const raw = { v: 1, at: 1, count: 0, prs: [], merged: true };
  assert.equal(readCache(raw)?.merged, true);
  assert.equal(readSnapshot(raw).merged, undefined);
});

test("updatedText", () => {
  assert.equal(updatedText(1000, 1000 * 1000 + 30_000), "just now");
  assert.equal(updatedText(1000, 1000 * 1000 + 5 * 60_000), "5m ago");
  assert.equal(updatedText(1000, 1000 * 1000 + 3 * 3600_000), "3h ago");
});

test("setBadge sets a count, clears on zero and survives a refusal", async () => {
  const calls: string[] = [];
  const nav = {
    setAppBadge: async (n: number) => void calls.push(`set ${n}`),
    clearAppBadge: async () => void calls.push("clear"),
  };
  await setBadge(4, nav);
  await setBadge(0, nav);
  await setBadge(1, { setAppBadge: async () => Promise.reject(new Error("no")) });
  await setBadge(1, {});
  assert.deepEqual(calls, ["set 4", "clear"]);
});
