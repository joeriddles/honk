import assert from "node:assert/strict";
import { test } from "node:test";
import { rebasePrompt } from "./prompt.ts";

const pr = { repo: "acme/web", number: 42, title: "Add a goose", url: "https://github.com/acme/web/pull/42" };

test("rebasePrompt names the PR", () => {
  const p = rebasePrompt(pr);
  assert.match(p, /acme\/web#42 \("Add a goose"\)/);
  assert.match(p, /https:\/\/github\.com\/acme\/web\/pull\/42/);
  assert.match(p, /wait for my review/);
});

test("rebasePrompt gives the stack position when honk knows it", () => {
  assert.match(rebasePrompt({ ...pr, stack: { position: 2, size: 3 } }), /2 of 3 in a gh stack/);
  assert.match(rebasePrompt(pr), /gh stack view/);
});
