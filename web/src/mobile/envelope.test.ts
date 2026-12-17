import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { seal } from "../crypto/seal.ts";
import { maxSkewMs, openEnvelope, sealEnvelope } from "./envelope.ts";

// natslink_test.go checks the same vector.
const vector = JSON.parse(
  readFileSync(new URL("../../../testdata/envelope-vector.json", import.meta.url), "utf8"),
) as { key: string; nonce: string; ts: number; type: string; body: unknown; plaintext: string; box: string };

const hex = (s: string) => Uint8Array.from(Buffer.from(s, "hex"));
const key = () => crypto.getRandomValues(new Uint8Array(32));

test("sealEnvelope matches the Go vector", async () => {
  const box = await sealEnvelope(hex(vector.key), vector.type, vector.body, {
    now: vector.ts,
    nonce: hex(vector.nonce),
  });
  assert.equal(Buffer.from(box).toString("hex"), vector.box);
  const env = await openEnvelope(hex(vector.key), box, vector.ts);
  assert.deepEqual(env, { v: 1, ts: vector.ts, type: vector.type, body: vector.body });
});

test("an envelope round trips and omits an empty body", async () => {
  const k = key();
  const env = await openEnvelope(k, await sealEnvelope(k, "ping"));
  assert.equal(env.type, "ping");
  assert.equal(env.v, 1);
  assert.equal("body" in env, false);
});

test("openEnvelope rejects another version", async () => {
  const k = key();
  const box = await seal(k, new TextEncoder().encode(JSON.stringify({ v: 2, ts: Date.now(), type: "x" })));
  await assert.rejects(openEnvelope(k, box), /version/);
});

test("openEnvelope enforces the time window", async () => {
  const k = key();
  const t = 1_800_000_000_000;
  const box = await sealEnvelope(k, "x", undefined, { now: t });
  await openEnvelope(k, box, t + maxSkewMs);
  await openEnvelope(k, box, t - maxSkewMs);
  await assert.rejects(openEnvelope(k, box, t + maxSkewMs + 1), /time/);
  await assert.rejects(openEnvelope(k, box, t - maxSkewMs - 1), /time/);
});

test("openEnvelope rejects the wrong key", async () => {
  const box = await sealEnvelope(key(), "x");
  await assert.rejects(openEnvelope(key(), box));
});
