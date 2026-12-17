import assert from "node:assert/strict";
import { test } from "node:test";
import { createUser } from "@nats-io/nkeys";
import { inboxPrefix, natsAuthenticator } from "./natsauth.ts";
import { deviceSubject, userPrefix } from "./payload.ts";

test("the authenticator sends the JWT and signs the nonce with the seed", () => {
  const kp = createUser();
  const seed = new TextDecoder().decode(kp.getSeed());
  const auth = natsAuthenticator({ user: "joe", jwt: "a.b.c", seed });
  const nonce = "abc123";
  const got = auth(nonce) as unknown as { jwt: string; nkey: string; sig: string };
  assert.equal(got.jwt, "a.b.c");
  assert.equal(got.nkey, kp.getPublicKey());
  assert.ok(kp.verify(new TextEncoder().encode(nonce), new Uint8Array(Buffer.from(got.sig, "base64"))));
});

test("subjects and the inbox live under the user prefix", () => {
  assert.equal(userPrefix("joe"), "honk.u.joe");
  assert.equal(deviceSubject("joe", "d1"), "honk.u.joe.d.d1");
  const a = inboxPrefix("joe");
  assert.ok(a.startsWith("honk.u.joe._INBOX."));
  assert.ok(a.length > "honk.u.joe._INBOX.".length);
  assert.notEqual(a, inboxPrefix("joe"));
});
