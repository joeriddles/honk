import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import vm from "node:vm";

type Handler = (event: unknown) => void;

// fakeIndexedDB keeps the one thing the worker uses: databases with object
// stores, and a transaction with get and put.
function fakeIndexedDB() {
  const dbs = new Map<string, Map<string, Map<string, unknown>>>();
  const opened: string[] = [];
  const closed = { n: 0 };
  const later = (f: () => void) => setTimeout(f, 0);
  const indexedDB = {
    open(name: string) {
      opened.push(name);
      const req: Record<string, any> = {};
      later(() => {
        const fresh = !dbs.has(name);
        if (fresh) dbs.set(name, new Map());
        const stores = dbs.get(name)!;
        const db = {
          createObjectStore: (s: string) => stores.set(s, new Map()),
          close: () => void closed.n++,
          transaction(s: string) {
            const data = stores.get(s);
            if (!data) throw new Error("no store " + s);
            const tx: Record<string, any> = {};
            let pending = 0;
            const done = () => --pending === 0 && later(() => tx.oncomplete?.());
            tx.objectStore = () => ({
              get(k: string) {
                const r: Record<string, any> = {};
                pending++;
                later(() => {
                  r.result = data.get(k);
                  r.onsuccess?.();
                  done();
                });
                return r;
              },
              put(v: unknown, k: string) {
                pending++;
                data.set(k, structuredClone(v));
                done();
              },
            });
            return tx;
          },
        };
        req.result = db;
        if (fresh) req.onupgradeneeded?.();
        req.onsuccess?.();
      });
      return req;
    },
  };
  return { indexedDB, dbs, opened, closed };
}

function load(idb = fakeIndexedDB()) {
  const handlers: Record<string, Handler> = {};
  const shown: { title: string; opts: { body: string; data: { url: string } } }[] = [];
  const opened: string[] = [];
  const badges: number[] = [];
  const self = {
    addEventListener: (type: string, h: Handler) => (handlers[type] = h),
    skipWaiting: () => {},
    clients: {
      claim: () => {},
      matchAll: async () => [],
      openWindow: async (u: string) => void opened.push(u),
    },
    registration: {
      scope: "https://example.invalid/honk/",
      showNotification: async (title: string, opts: never) => void shown.push({ title, opts }),
    },
    navigator: { setAppBadge: async (n: number) => void badges.push(n) },
  };
  const src = readFileSync(new URL("../../mobile-public/sw.js", import.meta.url), "utf8");
  vm.runInNewContext(src, { self, indexedDB: idb.indexedDB, setTimeout });
  return { handlers, shown, opened, badges, self, idb };
}

async function push(sw: ReturnType<typeof load>, data: unknown, raw = false) {
  let wait: Promise<unknown> = Promise.resolve();
  sw.handlers.push({
    data: data === undefined ? null : { json: () => (raw ? JSON.parse(data as string) : data) },
    waitUntil: (p: Promise<unknown>) => (wait = p),
  });
  await wait;
}

async function tap(sw: ReturnType<typeof load>, url: string) {
  let wait: Promise<unknown> = Promise.resolve();
  sw.handlers.notificationclick({
    notification: { close: () => {}, data: { url } },
    waitUntil: (p: Promise<unknown>) => (wait = p),
  });
  await wait;
}

test("push shows the title and body, and sets the badge", async () => {
  const sw = load();
  await push(sw, { title: "T", body: "B", url: "https://github.com/o/r/pull/1", count: 3 });
  assert.equal(sw.shown.length, 1);
  assert.equal(sw.shown[0].title, "T");
  assert.equal(sw.shown[0].opts.body, "B");
  assert.equal(sw.shown[0].opts.data.url, "https://github.com/o/r/pull/1");
  assert.deepEqual(sw.badges, [3]);
});

test("push with no readable data still shows a notification", async () => {
  const sw = load();
  await push(sw, undefined);
  await push(sw, "{bad", true);
  assert.deepEqual(sw.shown.map((s) => s.title), ["honk", "honk"]);
  assert.deepEqual(sw.badges, []);
});

test("push drops a URL that is not on GitHub", async () => {
  const sw = load();
  await push(sw, { title: "T", url: "https://github.com.evil.invalid/x", count: 1 });
  await push(sw, { title: "T", url: "javascript:alert(1)" });
  assert.deepEqual(sw.shown.map((s) => s.opts.data.url), ["", ""]);
});

test("push skips the badge when the API is missing", async () => {
  const sw = load();
  delete (sw.self.navigator as { setAppBadge?: unknown }).setAppBadge;
  await push(sw, { title: "T", count: 2 });
  assert.equal(sw.shown.length, 1);
});

test("a tap opens a GitHub URL, or the app for a batch", async () => {
  const sw = load();
  await tap(sw, "https://github.com/o/r/pull/1");
  await tap(sw, "");
  await tap(sw, "https://evil.invalid/");
  assert.deepEqual(sw.opened, [
    "https://github.com/o/r/pull/1",
    "https://example.invalid/honk/",
    "https://example.invalid/honk/",
  ]);
});

const row = (n: number, title = "T") => ({
  repo: "acme/app",
  number: n,
  title,
  url: `https://github.com/acme/app/pull/${n}`,
  kind: "review",
});

const cachedList = (sw: ReturnType<typeof load>) => sw.idb.dbs.get("honk")?.get("kv")?.get("list") as any;

test("push saves its rows, count and time in the page's idb-keyval store", async () => {
  const sw = load();
  await push(sw, { title: "T", count: 5, at: 1000, prs: [row(1), row(2)] });
  assert.deepEqual(sw.idb.opened, ["honk"]);
  const l = cachedList(sw);
  assert.equal(l.count, 5);
  assert.equal(l.at, 1000);
  assert.deepEqual(l.prs.map((r: { number: number }) => r.number), [1, 2]);
  assert.equal(sw.shown.length, 1);
  assert.deepEqual(sw.badges, [5]);
});

test("push keeps the cached list, and a pushed row replaces the same PR", async () => {
  const sw = load();
  const stored = {
    v: 1,
    at: 900,
    count: 3,
    group_by_repo: true,
    prs: [{ ...row(1, "old"), icon: "👀", incoming: true }, row(2), row(3)],
  };
  sw.idb.dbs.set("honk", new Map([["kv", new Map([["list", stored]])]]));
  await push(sw, { title: "T", count: 4, at: 1000, prs: [row(1, "new"), row(9)] });
  const l = cachedList(sw);
  assert.deepEqual(l.prs.map((r: { number: number }) => r.number), [1, 9, 2, 3]);
  assert.equal(l.prs[0].title, "new");
  assert.equal(l.count, 4);
  assert.equal(l.at, 1000);
  assert.equal(l.group_by_repo, true);
});

test("a push older than the cache leaves the cache alone", async () => {
  const sw = load();
  const stored = { v: 1, at: 2000, count: 1, group_by_repo: false, prs: [row(2)] };
  sw.idb.dbs.set("honk", new Map([["kv", new Map([["list", stored]])]]));
  await push(sw, { title: "T", count: 7, at: 1000, prs: [row(1)] });
  assert.deepEqual(cachedList(sw), stored);
  assert.equal(sw.shown.length, 1);
});

test("push drops a row with a URL that is not on GitHub", async () => {
  const sw = load();
  await push(sw, { title: "T", count: 2, at: 1, prs: [{ ...row(1), url: "https://evil.invalid/x" }, { ...row(2), number: "2" }, row(3)] });
  assert.deepEqual(cachedList(sw).prs.map((r: { number: number }) => r.number), [3]);
});

test("a failed cache write still shows the notification and the badge", async () => {
  const sw = load({ indexedDB: { open: () => { throw new Error("disk full"); } }, dbs: new Map(), opened: [], closed: { n: 0 } });
  await push(sw, { title: "T", count: 2, at: 1, prs: [row(1)] });
  assert.equal(sw.shown.length, 1);
  assert.deepEqual(sw.badges, [2]);
});

test("a database without the store still lets the push settle and closes the database", async () => {
  const idb = fakeIndexedDB();
  idb.dbs.set("honk", new Map());
  const sw = load(idb);
  await push(sw, { title: "T", count: 2, at: 1, prs: [row(1)] });
  assert.equal(sw.shown.length, 1);
  assert.deepEqual(sw.badges, [2]);
  assert.equal(idb.closed.n, 1);
});

test("a push-merged cache is marked, so the page takes the next live list", async () => {
  const sw = load();
  await push(sw, { title: "T", count: 1, at: 5, prs: [row(1)] });
  assert.equal(cachedList(sw).merged, true);
});

test("a push with no rows and no count writes nothing", async () => {
  const sw = load();
  await push(sw, { title: "T" });
  assert.equal(sw.idb.opened.length, 0);
});
