import assert from "node:assert/strict";
import { test } from "node:test";
import { PlainError } from "./errors.ts";
import { openLink } from "./pairing.ts";
import type { Paired } from "./store.ts";

const old = { deviceId: "d", key: new Uint8Array(32), natsURL: "wss://x.invalid", subject: "honk.d.d", name: "p", pairedAt: 0 } as unknown as Paired;

test("openLink tells a pairing with no NATS user to pair again", async () => {
  await assert.rejects(openLink(old), (e) => e instanceof PlainError && /Forget this pairing/.test(e.message));
});

test("openLink refuses a pairing that lacks the seed", async () => {
  await assert.rejects(openLink({ ...old, user: "joe", jwt: "j" }), PlainError);
});
