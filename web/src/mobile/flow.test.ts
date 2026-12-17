import assert from "node:assert/strict";
import { test } from "node:test";
import { deviceName, isIos, startStep, type Env } from "./flow.ts";

const env = (o: Partial<Env> = {}): Env => ({
  hasAccount: true,
  supported: true,
  ios: false,
  installed: false,
  permission: "default",
  paired: false,
  ...o,
});

test("iOS must install first", () => {
  assert.equal(startStep(env({ ios: true, permission: "granted" })), "install");
  assert.equal(startStep(env({ ios: true, installed: true })), "enable");
});

test("Android and desktop can skip the install", () => {
  assert.equal(startStep(env()), "enable");
  assert.equal(startStep(env({ permission: "granted" })), "scan");
});

test("denied, unsupported and paired", () => {
  assert.equal(startStep(env({ permission: "denied" })), "denied");
  assert.equal(startStep(env({ supported: false })), "unsupported");
  assert.equal(startStep(env({ paired: true, ios: true })), "paired");
});

test("a build without creds stops first", () => {
  assert.equal(startStep(env({ hasAccount: false, ios: true })), "noaccount");
});

test("device detection", () => {
  const iphone = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)";
  assert.equal(isIos(iphone, 5), true);
  assert.equal(isIos("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", 5), true);
  assert.equal(isIos("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", 0), false);
  assert.equal(deviceName(iphone, true), "iPhone");
  assert.equal(deviceName("Mozilla/5.0 (Linux; Android 15)", false), "Android phone");
});
