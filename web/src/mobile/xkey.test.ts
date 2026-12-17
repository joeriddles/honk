import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { createCurve, fromCurveSeed } from "@nats-io/nkeys";
import { headers } from "@nats-io/nats-core";
import { openEnvelope, sealEnvelope } from "./envelope.ts";
import { fromBase64Url } from "./payload.ts";
import { buildPairRequest, pairFromHeader } from "./xkey.ts";

// pair_test.go checks the same vector.
const vector = JSON.parse(readFileSync(new URL("../../../testdata/xkey-vector.json", import.meta.url), "utf8")) as {
  macSeed: string;
  macPublic: string;
  phoneSeed: string;
  phonePublic: string;
  nonce: string;
  plaintext: string;
  box: string;
};

const enc = (s: string) => new TextEncoder().encode(s);
const hex = (s: string) => Uint8Array.from(Buffer.from(s, "hex"));

test("the xkey box matches the Go vector", () => {
  const phone = fromCurveSeed(enc(vector.phoneSeed));
  const mac = fromCurveSeed(enc(vector.macSeed));
  assert.equal(phone.getPublicKey(), vector.phonePublic);
  assert.equal(mac.getPublicKey(), vector.macPublic);
  const box = phone.seal(enc(vector.plaintext), vector.macPublic, hex(vector.nonce));
  assert.equal(Buffer.from(box).toString("hex"), vector.box);
  const plain = mac.open(hex(vector.box), vector.phonePublic);
  assert.equal(new TextDecoder().decode(plain!), vector.plaintext);
});

test("buildPairRequest makes the vector request from fixed keys", () => {
  const body = JSON.parse(vector.plaintext).body as { name: string; push: unknown; key: string };
  const req = buildPairRequest(
    vector.macPublic,
    { name: body.name, push: body.push },
    {
      now: 1700000000000,
      nonce: hex(vector.nonce),
      kp: fromCurveSeed(enc(vector.phoneSeed)),
      deviceKey: fromBase64Url(body.key),
    },
  );
  assert.equal(req.from, vector.phonePublic);
  assert.equal(Buffer.from(req.box).toString("hex"), vector.box);
});

test("buildPairRequest seals a fresh device key to the code's xkey", async () => {
  const mac = createCurve();
  const push = { endpoint: "https://push.example.invalid/x", p256dh: "a", auth: "b" };
  const req = buildPairRequest(mac.getPublicKey(), { name: "Phone", push });
  assert.equal(req.deviceKey.length, 32);
  const env = JSON.parse(new TextDecoder().decode(mac.open(req.box, req.from)!));
  assert.equal(env.v, 1);
  assert.equal(env.type, "pair");
  assert.deepEqual(env.body.push, push);
  assert.deepEqual(fromBase64Url(env.body.key), req.deviceKey);
  const again = buildPairRequest(mac.getPublicKey(), { name: "Phone", push });
  assert.notDeepEqual(again.deviceKey, req.deviceKey);
  assert.notEqual(again.from, req.from);
  assert.throws(() => buildPairRequest("XNOTAKEY", { name: "Phone", push }));
});

test("the phone opens the reply with its device key", async () => {
  const mac = createCurve();
  const req = buildPairRequest(mac.getPublicKey(), { name: "Phone", push: {} });
  const key = fromBase64Url(
    JSON.parse(new TextDecoder().decode(mac.open(req.box, req.from)!)).body.key,
  );
  const env = await openEnvelope(key, await sealEnvelope(key, "pair.ok"));
  assert.equal(env.type, "pair.ok");
  await assert.rejects(openEnvelope(crypto.getRandomValues(new Uint8Array(32)), await sealEnvelope(key, "pair.ok")));
});

test("the sender header keeps its name", () => {
  const h = headers();
  h.set(pairFromHeader, "XABC");
  assert.deepEqual([...h.keys()], ["Honk-Xkey"]);
  assert.equal(h.get("Honk-Xkey"), "XABC");
});
