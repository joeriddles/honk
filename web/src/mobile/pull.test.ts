import assert from "node:assert/strict";
import { test } from "node:test";
import { createFlight, holdOffset, idle, isPulling, maxPull, offset, pullDistance, slop, startRefresh, step, threshold, type PullEvent, type PullState } from "./pull.ts";

const run = (events: PullEvent[], from: PullState = idle) => {
  let state = from;
  let refresh = false;
  for (const e of events) {
    const r = step(state, e);
    state = r.state;
    refresh = refresh || r.refresh;
  }
  return { state, refresh };
};
const start = (y = 100, atTop = true, touches = 1, x = 100): PullEvent => ({ t: "start", x, y, atTop, touches });
const move = (y: number, atTop = true, touches = 1, x = 100): PullEvent => ({ t: "move", x, y, atTop, touches });
// A pull of d px after resistance needs 2d px of finger travel.
const drag = (d: number) => move(100 + d * 2);

test("resistance halves the finger travel and caps the pull", () => {
  assert.equal(pullDistance(-30), 0);
  assert.equal(pullDistance(40), 20);
  assert.equal(pullDistance(10_000), maxPull);
});

test("a short pull springs back and does not refresh", () => {
  const r = run([start(), drag(threshold - 1), { t: "end" }]);
  assert.equal(r.refresh, false);
  assert.deepEqual(r.state, idle);
});

test("a pull past the threshold refreshes on release", () => {
  const r = run([start(), drag(threshold), { t: "end" }]);
  assert.equal(r.refresh, true);
  assert.equal(r.state.phase, "refreshing");
  assert.equal(offset(r.state), holdOffset);
});

test("the phase follows the distance, and a pull back disarms", () => {
  const s1 = run([start(), drag(threshold)]).state;
  assert.equal(s1.phase, "ready");
  const s2 = run([drag(threshold - 10)], s1).state;
  assert.equal(s2.phase, "pulling");
  assert.equal(run([{ t: "end" }], s2).refresh, false);
});

test("a gesture that does not start at the top does nothing", () => {
  const r = run([start(100, false), drag(threshold), { t: "end" }]);
  assert.equal(r.refresh, false);
  assert.deepEqual(r.state, idle);
});

test("a scroll away from the top ends the gesture", () => {
  const r = run([start(), drag(30), move(300, false), drag(threshold), { t: "end" }]);
  assert.equal(r.refresh, false);
});

test("a second finger ends the gesture", () => {
  assert.deepEqual(run([start(), drag(30), move(300, true, 2)]).state, idle);
  assert.deepEqual(run([start(100, true, 2)]).state, idle);
});

test("an upward move keeps tracking and does not pull", () => {
  const s = run([start(), move(60)]).state;
  assert.equal(s.phase, "tracking");
  assert.equal(isPulling(s), false);
  assert.equal(offset(s), 0);
});

test("only a pull in progress blocks the page scroll", () => {
  assert.equal(isPulling(run([start()]).state), false);
  assert.equal(isPulling(run([start(), drag(10)]).state), true);
  assert.equal(isPulling(run([start(), drag(threshold), { t: "end" }]).state), false);
});

test("while a refresh runs, touches change nothing until done", () => {
  const busy = run([start(), drag(threshold), { t: "end" }]).state;
  const r = run([start(), drag(threshold), { t: "end" }], busy);
  assert.equal(r.refresh, false);
  assert.equal(r.state.phase, "refreshing");
  assert.deepEqual(run([{ t: "done" }], busy).state, idle);
});

test("cancel drops the gesture", () => {
  assert.deepEqual(run([start(), drag(threshold), { t: "cancel" }]).state, idle);
});

test("the flight allows one request at a time", () => {
  const f = createFlight();
  const a = f.begin();
  assert.ok(a);
  assert.equal(f.begin(), undefined);
  assert.equal(f.busy(), true);
  f.end(a);
  assert.equal(f.busy(), false);
  assert.ok(f.begin());
});

test("a late end of a cancelled request does not free a newer one", () => {
  const f = createFlight();
  const old = f.begin()!;
  f.cancel();
  const fresh = f.begin();
  assert.ok(fresh);
  f.end(old);
  assert.equal(f.busy(), true);
  assert.equal(f.begin(), undefined);
  f.end(fresh);
  assert.equal(f.busy(), false);
});

test("a move under the slop does not start a pull", () => {
  const s = run([start(), move(100 + slop - 1)]).state;
  assert.equal(s.phase, "tracking");
  assert.equal(isPulling(s), false);
  assert.equal(isPulling(run([start(), move(100 + slop)]).state), true);
});

test("a move that leads sideways ends the gesture for this touch", () => {
  const s = run([start(), move(104, true, 1, 130)]).state;
  assert.deepEqual(s, idle);
  // A later downward move of the same touch does not pull.
  const r = run([move(100 + threshold * 4, true, 1, 130), { t: "end" }], s);
  assert.equal(r.refresh, false);
  assert.deepEqual(r.state, idle);
});

test("a move that leads down wins over a small sideways drift", () => {
  assert.equal(isPulling(run([start(), move(130, true, 1, 112)]).state), true);
  assert.equal(run([start(), move(108, true, 1, 105)]).state.phase, "tracking");
});

test("a finger that comes back to the start re-anchors the pull", () => {
  const up = run([start(), drag(30), move(100)]).state;
  assert.deepEqual(up, { phase: "tracking", startX: 100, startY: 100 });
  const above = run([start(), drag(30), move(40)]).state;
  assert.deepEqual(above, { phase: "tracking", startX: 100, startY: 40 });
  // From the new anchor, the pull measures from y = 40.
  const s = run([move(40 + slop + 20)], above).state;
  assert.ok(s.phase === "pulling" && s.dist === (slop + 20) * 0.5);
});

test("startRefresh follows the promise of a request that already runs", async () => {
  let finish!: () => void;
  const running = new Promise<void>((r) => (finish = r));
  let done = 0;
  startRefresh(() => running, () => done++);
  await Promise.resolve();
  assert.equal(done, 0);
  finish();
  await running;
  await Promise.resolve();
  assert.equal(done, 1);
});

test("startRefresh calls done when there is nothing to wait for or the call throws", () => {
  let done = 0;
  startRefresh(() => undefined, () => done++);
  assert.equal(done, 1);
  const log = console.error;
  console.error = () => {};
  try {
    startRefresh(() => {
      throw new Error("boom");
    }, () => done++);
  } finally {
    console.error = log;
  }
  assert.equal(done, 2);
});

test("startRefresh calls done when the promise rejects", async () => {
  let done = 0;
  const log = console.error;
  console.error = () => {};
  try {
    startRefresh(() => Promise.reject(new Error("no")), () => done++);
    await new Promise((r) => setTimeout(r, 0));
  } finally {
    console.error = log;
  }
  assert.equal(done, 1);
});

test("the flight tells who owns it", () => {
  const f = createFlight();
  const a = f.begin()!;
  assert.equal(f.owns(a), true);
  f.cancel();
  assert.equal(f.owns(a), false);
});
