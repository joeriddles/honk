import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { encodePayload, parsePayload, toBase64Url, type PairingPayload } from "./payload.ts";

const good = (): PairingPayload => ({
  v: 1,
  u: "wss://example.invalid:443",
  s: "honk.u.joe-1.pair.abc_DEF-123",
  d: "dev_ID-1",
  x: "XB5U5EE3XZ774RGEMWRCAA35MCHOGWEX2MPPS4XQP52ISLFQ647RHUN5",
  p: toBase64Url(Uint8Array.from([4, ...new Uint8Array(64).fill(9)])),
  n: "joe-1",
  j: "eyJ0eXAiOiJKV1QifQ.eyJuYW1lIjoiam9lLTEifQ.c2ln",
  e: "SU" + "A".repeat(56),
});

test("parsePayload round trips, also with white space", () => {
  const code = encodePayload(good());
  assert.ok(code.startsWith("honk1."));
  assert.deepEqual(parsePayload(code), good());
  assert.deepEqual(parsePayload(`  ${code.slice(0, 20)}\n ${code.slice(20)} `), good());
});

test("parsePayload rejects a bad code", () => {
  const bad = (patch: Partial<Record<keyof PairingPayload, unknown>>) =>
    encodePayload({ ...good(), ...patch } as PairingPayload);
  assert.throws(() => parsePayload("https://example.invalid"), /not a honk/);
  assert.throws(() => parsePayload("honk1.!!!"), /damaged/);
  assert.throws(() => parsePayload("honk1." + toBase64Url(new TextEncoder().encode("[1"))), /damaged/);
  assert.throws(() => parsePayload(bad({ v: 2 })), /newer/);
  assert.throws(() => parsePayload(bad({ u: "http://x" })), /server/);
  assert.throws(() => parsePayload(bad({ u: "ws://example.invalid" })), /server/);
  assert.throws(() => parsePayload(bad({ u: "wss://user:pw@example.invalid" })), /server/);
  assert.throws(() => parsePayload(bad({ u: "wss://user@example.invalid" })), /server/);
  assert.throws(() => parsePayload(bad({ d: "a".repeat(65) })), /device id/);
  assert.throws(() => parsePayload(bad({ d: "" })), /"d"/);
  assert.throws(() => parsePayload(bad({ u: "nats://x:4222" })), /server/);
  assert.throws(() => parsePayload(bad({ s: "honk.u.joe-1.d.abc" })), /subject/);
  assert.throws(() => parsePayload(bad({ s: "honk.u.joe-1.pair." })), /subject/);
  assert.throws(() => parsePayload(bad({ s: "honk.pair.abc" })), /subject/);
  assert.throws(() => parsePayload(bad({ s: "honk.u.eve.pair.abc" })), /subject/);
  assert.throws(() => parsePayload(bad({ n: "joe.1", s: "honk.u.joe.1.pair.abc" })), /user name/);
  assert.throws(() => parsePayload(bad({ n: "Joe" })), /user name/);
  assert.throws(() => parsePayload(bad({ n: ">" })), /user name/);
  assert.throws(() => parsePayload(bad({ n: undefined })), /"n"/);
  assert.throws(() => parsePayload(bad({ j: "not-a-jwt" })), /NATS user/);
  assert.throws(() => parsePayload(bad({ j: undefined })), /"j"/);
  assert.throws(() => parsePayload(bad({ e: "SU" + "A".repeat(55) })), /NATS key/);
  assert.throws(() => parsePayload(bad({ e: "UA" + "A".repeat(56) })), /NATS key/);
  assert.throws(() => parsePayload(bad({ e: undefined })), /"e"/);
  assert.throws(() => parsePayload(bad({ d: "a b" })), /device id/);
  assert.throws(() => parsePayload(bad({ d: undefined })), /"d"/);
  assert.throws(() => parsePayload(bad({ x: "XB5U5EE3" })), /bad key/);
  assert.throws(() => parsePayload(bad({ x: "S" + good().x.slice(1) })), /bad key/);
  assert.throws(() => parsePayload(bad({ x: undefined })), /"x"/);
  assert.throws(() => parsePayload(bad({ p: toBase64Url(new Uint8Array(65)) })), /push key/);
  assert.throws(() => parsePayload(bad({ p: "short" })), /push key/);
});

test("a code with a device key and no xkey is invalid", () => {
  const { x: _x, ...rest } = good();
  const old = { ...rest, k: toBase64Url(new Uint8Array(32).fill(7)) };
  assert.throws(() => parsePayload(encodePayload(old as unknown as PairingPayload)), /"x"/);
});

test("ws is fine for the local machine only", () => {
  for (const u of ["ws://localhost:8080", "ws://127.0.0.1:8080"]) {
    assert.equal(parsePayload(encodePayload({ ...good(), u })).u, u);
  }
  assert.equal(parsePayload(encodePayload({ ...good(), d: "a".repeat(64) })).d.length, 64);
});

// The Go side tests the same file, so the two sides agree on the code.
test("parsePayload reads the code that the Mac makes", () => {
  const vector = JSON.parse(readFileSync(new URL("../../../testdata/pairing-vector.json", import.meta.url), "utf8"));
  assert.deepEqual(parsePayload(vector.code), vector.payload);
  assert.equal(encodePayload(vector.payload), vector.code);
});
