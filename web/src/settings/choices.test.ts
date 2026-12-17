import assert from "node:assert/strict";
import { test } from "node:test";
import { daySummary, endHours, hourLabel, pollChoices, sameOrg, startHours, toggle, withValue } from "./choices.ts";

test("daySummary names common sets in a word", () => {
  assert.equal(daySummary([]), "No days");
  assert.equal(daySummary([0, 1, 2, 3, 4, 5, 6]), "Every day");
  assert.equal(daySummary([1, 2, 3, 4, 5]), "Weekdays");
  assert.equal(daySummary([6, 0]), "Weekends");
  assert.equal(daySummary([0, 3, 1]), "Mon, Wed, Sun");
});

test("hourLabel names noon and midnight", () => {
  assert.equal(hourLabel(0), "Midnight");
  assert.equal(hourLabel(9), "9 AM");
  assert.equal(hourLabel(12), "Noon");
  assert.equal(hourLabel(18), "6 PM");
  assert.equal(hourLabel(24), "Midnight");
});

test("the workday hours keep the start before the end", () => {
  assert.deepEqual(startHours(3).map((c) => c.value), [0, 1, 2]);
  assert.deepEqual(endHours(21).map((c) => c.value), [22, 23, 24]);
  assert.equal(startHours(24).length, 24);
  assert.equal(endHours(0).length, 24);
});

test("withValue adds a value that no choice has", () => {
  assert.equal(withValue(pollChoices, 5, "minutes"), pollChoices);
  const got = withValue(pollChoices, 3, "minutes");
  assert.deepEqual(got.map((c) => c.value), [1, 2, 3, 5, 10, 15]);
  assert.equal(got[2].label, "3 minutes");
});

test("toggle adds or removes, and orgs match without case", () => {
  assert.deepEqual(toggle([1, 2], 3), [1, 2, 3]);
  assert.deepEqual(toggle([1, 2], 1), [2]);
  assert.deepEqual(toggle(["Acme"], "acme", sameOrg), []);
});
