import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { open, seal } from "./seal.ts";

// devices_test.go checks the same vector.
const vector = JSON.parse(
  readFileSync(new URL("../../../testdata/seal-vector.json", import.meta.url), "utf8"),
) as { key: string; nonce: string; plaintext: string; box: string };

const hex = (s: string) => Uint8Array.from(Buffer.from(s, "hex"));
const text = new TextEncoder();

test("seal and open match the Go vector", async () => {
  const key = hex(vector.key);
  const box = await seal(key, text.encode(vector.plaintext), hex(vector.nonce));
  assert.equal(Buffer.from(box).toString("hex"), vector.box);
  const msg = await open(key, hex(vector.box));
  assert.equal(new TextDecoder().decode(msg), vector.plaintext);
});

test("open round trips and rejects a changed box or the wrong key", async () => {
  const key = crypto.getRandomValues(new Uint8Array(32));
  const msg = text.encode('{"type":"list"}');
  const box = await seal(key, msg);
  assert.equal(box.length, 12 + msg.length + 16);
  assert.deepEqual(await open(key, box), msg);
  assert.notDeepEqual((await seal(key, msg)).subarray(0, 12), box.subarray(0, 12));

  const bad = box.slice();
  bad[bad.length - 1] ^= 1;
  await assert.rejects(open(key, bad));
  await assert.rejects(open(crypto.getRandomValues(new Uint8Array(32)), box));
  await assert.rejects(open(key, box.subarray(0, 27)));
});
