import assert from "node:assert/strict";
import { test } from "node:test";
import { countdown } from "./status.ts";

test("countdown", () => {
  assert.equal(countdown(120_000), "2:00");
  assert.equal(countdown(65_001), "1:06");
  assert.equal(countdown(-5), "0:00");
});
