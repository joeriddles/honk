// The logic of the pull-to-refresh gesture, without the DOM. Pull.tsx feeds it
// touch events.

export const threshold = 70; // pull, after resistance, that arms a refresh
export const maxPull = 120;
export const holdOffset = 48; // where the content rests while a refresh runs
const resistance = 0.5;
export const slop = 10; // finger travel, in px, before the page reads the direction

export type PullState =
  | { phase: "idle" }
  | { phase: "tracking"; startX: number; startY: number } // finger down at the top, no pull yet
  | { phase: "pulling"; startY: number; dist: number }
  | { phase: "ready"; startY: number; dist: number }
  | { phase: "refreshing" };

export type PullEvent =
  | { t: "start"; x: number; y: number; atTop: boolean; touches: number }
  | { t: "move"; x: number; y: number; atTop: boolean; touches: number }
  | { t: "end" }
  | { t: "cancel" }
  | { t: "done" };

export const idle: PullState = { phase: "idle" };

export const pullDistance = (dy: number): number => Math.min(Math.max(dy, 0) * resistance, maxPull);

// step gives the next state. refresh is true when the finger lifts past the
// threshold: the caller then starts a refresh and sends done when it ends.
export function step(s: PullState, e: PullEvent): { state: PullState; refresh: boolean } {
  const to = (state: PullState, refresh = false) => ({ state, refresh });
  if (s.phase === "refreshing") return to(e.t === "done" ? idle : s);
  switch (e.t) {
    case "start":
      return to(e.atTop && e.touches === 1 ? { phase: "tracking", startX: e.x, startY: e.y } : idle);
    case "move": {
      if (s.phase === "idle") return to(s);
      if (!e.atTop || e.touches !== 1) return to(idle);
      const dy = e.y - s.startY;
      if (s.phase === "tracking") {
        const dx = e.x - s.startX;
        if (dy <= 0) return to({ phase: "tracking", startX: e.x, startY: e.y });
        if (Math.abs(dx) >= slop && Math.abs(dx) > dy) return to(idle); // a sideways swipe
        if (dy < slop || dy <= Math.abs(dx)) return to(s);
      }
      const dist = pullDistance(dy);
      if (dist === 0) return to({ phase: "tracking", startX: e.x, startY: e.y });
      return to({ phase: dist >= threshold ? "ready" : "pulling", startY: s.startY, dist });
    }
    case "end":
      return s.phase === "ready" ? to({ phase: "refreshing" }, true) : to(idle);
    case "cancel":
      return to(idle);
    case "done":
      return to(s);
  }
}

// startRefresh runs refresh and calls done when its promise ends. It calls
// done at once when refresh throws or has nothing to wait for.
export function startRefresh(refresh: () => Promise<void> | undefined, done: () => void): void {
  let p: Promise<void> | undefined;
  try {
    p = refresh();
  } catch (e) {
    console.error("refresh", e);
  }
  if (!p) return done();
  p.catch((e) => console.error("refresh", e)).then(done);
}

// isPulling tells if the page must stop its own scroll for this gesture.
export const isPulling = (s: PullState): boolean => s.phase === "pulling" || s.phase === "ready";

// offset is how far the content moves down.
export function offset(s: PullState): number {
  if (s.phase === "pulling" || s.phase === "ready") return s.dist;
  return s.phase === "refreshing" ? holdOffset : 0;
}

// Flight lets one request run at a time. Each begin gives a token that
// end must return. A cancel drops the running request, so its late end does
// not free a newer one.
export type Flight = { begin(): symbol | undefined; end(token: symbol): void; cancel(): void; busy(): boolean; owns(token: symbol): boolean };

export function createFlight(): Flight {
  let current: symbol | undefined;
  return {
    begin() {
      if (current) return undefined;
      return (current = Symbol("flight"));
    },
    end(token) {
      if (current === token) current = undefined;
    },
    cancel() {
      current = undefined;
    },
    busy: () => current !== undefined,
    owns: (token) => current === token,
  };
}
