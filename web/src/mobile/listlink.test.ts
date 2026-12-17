import assert from "node:assert/strict";
import { test } from "node:test";
import { openEnvelope, sealEnvelope } from "./envelope.ts";
import { withPush, fetchList, pullTimeoutMs, requestTimeoutMs, listSubject, samePush, sendPushUpdate, watchList, type Link } from "./listlink.ts";
import type { Paired } from "./store.ts";

const key = (n: number) => new Uint8Array(32).fill(n) as Uint8Array<ArrayBuffer>;
const paired: Paired = { deviceId: "d1", key: key(1), natsURL: "wss://example.invalid", user: "u1", jwt: "a.b.c", seed: "SU", subject: "honk.u.u1.d.d1", name: "Phone", pairedAt: 0 };
const body = { v: 1, at: 7, count: 1, group_by_repo: false, prs: [{ repo: "a/b", number: 1, title: "T", url: "https://github.com/a/b/pull/1", kind: "review" }] };

// macReply plays the Mac: it answers a request with the box that make gives.
function link(make: (subject: string, data: Uint8Array) => Promise<Uint8Array>): Link & { handlers: ((d: Uint8Array) => void)[]; subjects: string[] } {
  const handlers: ((d: Uint8Array) => void)[] = [];
  const subjects: string[] = [];
  return {
    handlers,
    subjects,
    request: (s, d) => make(s, d),
    subscribe: (s, h) => {
      subjects.push(s);
      handlers.push(h);
      return () => handlers.splice(handlers.indexOf(h), 1);
    },
    close: async () => {},
  };
}

test("fetchList seals a list request and reads the snapshot", async () => {
  let asked = "";
  const l = link(async (subject, data) => {
    const env = await openEnvelope(paired.key, data as Uint8Array<ArrayBuffer>);
    asked = `${subject} ${env.type}`;
    return sealEnvelope(paired.key, "list", body);
  });
  const out = await fetchList(l, paired);
  assert.equal(asked, "honk.u.u1.d.d1 list");
  assert.ok(out.state === "live");
  assert.equal(out.list.count, 1);
});

test("only a pull sends the refresh flag and waits longer", async () => {
  const seen: { body: unknown; timeout: number }[] = [];
  const l: Link = {
    request: async (_s, d, timeout) => {
      const env = await openEnvelope(paired.key, d as Uint8Array<ArrayBuffer>);
      seen.push({ body: env.body, timeout });
      return sealEnvelope(paired.key, "list", body);
    },
    subscribe: () => () => {},
    close: async () => {},
  };
  await fetchList(l, paired);
  await fetchList(l, paired, true);
  assert.deepEqual(seen, [
    { body: undefined, timeout: requestTimeoutMs },
    { body: { refresh: true }, timeout: pullTimeoutMs },
  ]);
  assert.ok(pullTimeoutMs > requestTimeoutMs);
});

test("fetchList reports list.none, a timeout and a bad key as separate outcomes", async () => {
  assert.deepEqual(await fetchList(link(async () => sealEnvelope(paired.key, "list.none")), paired), { state: "none" });
  assert.deepEqual(await fetchList(link(() => Promise.reject(new Error("timeout"))), paired), { state: "offline" });
  assert.deepEqual(await fetchList(link(async () => sealEnvelope(key(9), "list", body)), paired), { state: "offline" });
  assert.deepEqual(await fetchList(link(async () => sealEnvelope(paired.key, "list", { v: 1 })), paired), { state: "offline" });
});

test("fetchList names a clock difference", async () => {
  const l = link(async () => sealEnvelope(paired.key, "list", body, { now: Date.now() - 10 * 60_000 }));
  assert.deepEqual(await fetchList(l, paired), { state: "clock" });
});

test("watchList reads published lists and drops the rest", async () => {
  const l = link(async () => new Uint8Array());
  const got: number[] = [];
  const stop = watchList(l, paired, (s) => got.push(s.count));
  assert.deepEqual(l.subjects, [listSubject(paired)]);
  assert.equal(listSubject(paired), "honk.u.u1.d.d1.list");
  const [h] = l.handlers;
  h(await sealEnvelope(paired.key, "list", body));
  h(await sealEnvelope(key(9), "list", body));
  h(new Uint8Array([1, 2, 3]));
  h(await sealEnvelope(paired.key, "other", body));
  await new Promise((r) => setTimeout(r, 20));
  assert.deepEqual(got, [1]);
  stop();
  assert.equal(l.handlers.length, 0);
});

test("sendPushUpdate sends the subscription and waits for push.ok", async () => {
  const sub = { endpoint: "https://push.example/x", p256dh: "p", auth: "a" };
  let sent: unknown;
  const ok = link(async (_s, d) => {
    sent = (await openEnvelope(paired.key, d as Uint8Array<ArrayBuffer>)).body;
    return sealEnvelope(paired.key, "push.ok");
  });
  assert.equal(await sendPushUpdate(ok, paired, sub), true);
  assert.deepEqual(sent, sub);
  assert.equal(await sendPushUpdate(link(async () => sealEnvelope(paired.key, "push.error")), paired, sub), false);
  assert.equal(await sendPushUpdate(link(() => Promise.reject(new Error("x"))), paired, sub), false);
});

test("samePush compares the three fields", () => {
  const a = { endpoint: "e", p256dh: "p", auth: "a" };
  assert.equal(samePush(a, { ...a }), true);
  assert.equal(samePush(a, { ...a, auth: "b" }), false);
  assert.equal(samePush(undefined, a), false);
});

test("withPush changes the same device only, and never brings back a forgotten pairing", () => {
  const sub = { endpoint: "e", p256dh: "p", auth: "a" };
  assert.deepEqual(withPush(paired, "d1", sub)?.push, sub);
  assert.equal(withPush(paired, "other", sub), paired);
  assert.equal(withPush(undefined, "d1", sub), undefined);
});
