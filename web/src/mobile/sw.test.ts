import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import vm from "node:vm";

type Handler = (event: unknown) => void;

function load() {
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
  vm.runInNewContext(src, { self });
  return { handlers, shown, opened, badges, self };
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
