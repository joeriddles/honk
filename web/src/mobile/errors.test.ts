import assert from "node:assert/strict";
import { test } from "node:test";
import { ClockError } from "./envelope.ts";
import { clockMessage, explain, needsTapMessage, PlainError } from "./errors.ts";
import { sameBytes, withTimeout } from "./util.ts";

test("explain maps errors to plain messages", () => {
  assert.deepEqual(explain(new DOMException("raw text", "NotAllowedError")), { message: needsTapMessage, needsTap: true });
  assert.equal(explain(new ClockError()).message, clockMessage);
  assert.equal(explain(new PlainError("Fine as it is.")).message, "Fine as it is.");
  assert.match(explain(new Error("request timeout")).message, /did not answer/);
  const raw = explain(new DOMException("secret detail", "SecurityError"));
  assert.doesNotMatch(raw.message, /secret/);
  assert.equal(raw.needsTap, false);
  assert.doesNotMatch(explain(new DOMException("decrypt failed", "OperationError")).message, /decrypt/);
});

test("sameBytes compares key bytes", () => {
  const a = Uint8Array.from([4, 1, 2]);
  assert.equal(sameBytes(a.buffer, Uint8Array.from([4, 1, 2])), true);
  assert.equal(sameBytes(a, Uint8Array.from([4, 1, 2])), true);
  assert.equal(sameBytes(a.buffer, Uint8Array.from([4, 1, 3])), false);
  assert.equal(sameBytes(a.buffer, Uint8Array.from([4, 1])), false);
  assert.equal(sameBytes(null, a), false);
  const view = new Uint8Array([9, 4, 1, 2, 9]).subarray(1, 4);
  assert.equal(sameBytes(view, a), true);
});

test("withTimeout rejects a promise that hangs", async () => {
  await assert.rejects(withTimeout(new Promise(() => {}), 10, "late"), /late/);
  assert.equal(await withTimeout(Promise.resolve(1), 10, "late"), 1);
});
