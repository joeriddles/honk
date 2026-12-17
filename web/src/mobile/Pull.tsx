import { useEffect, useRef, useState, type ReactNode } from "react";
import { idle, isPulling, offset, startRefresh, step, threshold, type PullEvent, type PullState } from "./pull.ts";

// PullToRefresh wraps the list. refresh returns the promise of the request
// that runs, new or old, or undefined when there is nothing to wait for.
export function PullToRefresh({ refresh, children }: { refresh: () => Promise<void> | undefined; children: ReactNode }) {
  const [view, setView] = useState<PullState>(idle);
  const latest = useRef(refresh);
  latest.current = refresh;

  useEffect(() => {
    let state: PullState = idle;
    const send = (e: PullEvent) => {
      const r = step(state, e);
      state = r.state;
      setView(state);
      if (!r.refresh) return;
      startRefresh(() => latest.current(), () => send({ t: "done" }));
    };
    const info = (ev: TouchEvent) => ({ x: ev.touches[0]?.clientX ?? 0, y: ev.touches[0]?.clientY ?? 0, atTop: window.scrollY <= 0, touches: ev.touches.length });
    // The move listener is not passive, so it can stop the page scroll. It
    // exists only while a touch may become a pull.
    const moveOpts = { passive: false } as const;
    let moving = false;
    const unmove = () => {
      if (moving) document.removeEventListener("touchmove", onMove);
      moving = false;
    };
    const onStart = (ev: TouchEvent) => {
      unmove();
      send({ t: "start", ...info(ev) });
      if (state.phase === "tracking") {
        document.addEventListener("touchmove", onMove, moveOpts);
        moving = true;
      }
    };
    const onMove = (ev: TouchEvent) => {
      if (state.phase === "idle" || state.phase === "refreshing") return;
      send({ t: "move", ...info(ev) });
      if (isPulling(state) && ev.cancelable) ev.preventDefault();
    };
    const onEnd = () => {
      unmove();
      send({ t: "end" });
    };
    const onCancel = () => {
      unmove();
      send({ t: "cancel" });
    };
    document.addEventListener("touchstart", onStart, { passive: true });
    document.addEventListener("touchend", onEnd, { passive: true });
    document.addEventListener("touchcancel", onCancel, { passive: true });
    return () => {
      document.removeEventListener("touchstart", onStart);
      unmove();
      document.removeEventListener("touchend", onEnd);
      document.removeEventListener("touchcancel", onCancel);
    };
  }, []);

  const y = offset(view);
  const dragging = isPulling(view);
  const ready = view.phase === "ready";
  const label = view.phase === "refreshing" ? "Refreshing…" : ready ? "Release to refresh" : "Pull to refresh";
  const progress = Math.min(Math.max((y - 12) / (threshold - 12), 0), 1);
  return (
    <div className={dragging ? "ptr drag" : "ptr"}>
      <div
        className="ptr-ind"
        aria-hidden={y === 0}
        style={{ transform: `translateY(${y - 40}px)`, opacity: view.phase === "refreshing" ? 1 : progress }}
      >
        {view.phase === "refreshing" ? <span className="ptr-spin" /> : <span className={ready ? "ptr-arrow up" : "ptr-arrow"}>↓</span>}
        <span>{label}</span>
      </div>
      <div className="ptr-body" style={{ transform: y ? `translateY(${y}px)` : undefined }}>
        {children}
      </div>
    </div>
  );
}
