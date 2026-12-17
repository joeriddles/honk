import { useEffect, useRef, useState } from "react";
import { fetchList, samePush, sendPushUpdate, watchList, type Link, type Outcome } from "./listlink.ts";
import { isNewer, listLines, readCache, safeURL, setBadge, updatedText, type ListSnapshot, type Line } from "./list.ts";
import { PlainError } from "./errors.ts";
import { currentPush, openLink } from "./pairing.ts";
import { loadList, saveList, updatePush, type Paired, type PushBody } from "./store.ts";

const retryMs = 3_000;

type Status = "loading" | Outcome["state"];

// PrList shows the cached list at once. While the page is visible, it asks
// the Mac for the list, and takes the lists that the Mac sends after a poll.
// A hidden page closes its NATS connection and opens it again when it shows.
export function PrList({ paired, onPush }: { paired: Paired; onPush: (push: PushBody) => void }) {
  // The effect depends on the device only, so a new push subscription does
  // not restart the session. It reads the latest record from the ref.
  const latest = useRef(paired);
  latest.current = paired;
  const pushed = useRef(onPush);
  pushed.current = onPush;
  const [list, setList] = useState<ListSnapshot>();
  const [status, setStatus] = useState<Status>("loading");
  const [now, setNow] = useState(Date.now());
  // problem is a message that only a new pairing fixes. It replaces the status.
  const [problem, setProblem] = useState("");

  useEffect(() => {
    let alive = true;
    let link: Link | undefined;
    let unwatch: (() => void) | undefined;
    let run = 0; // a hide or a new show ends the older run
    let cached: ListSnapshot | undefined;

    const take = (next: ListSnapshot) => {
      if (!alive || !isNewer(next, cached)) return;
      cached = next;
      setList(next);
      setNow(Date.now());
      void saveList(next).catch((e) => console.error("save the list", e));
      void setBadge(next.count);
    };

    const stop = async () => {
      run++;
      unwatch?.();
      unwatch = undefined;
      const l = link;
      link = undefined;
      await l?.close().catch(() => {});
    };

    const start = async () => {
      const mine = ++run;
      setStatus("loading");
      setProblem("");
      let l: Link;
      try {
        l = await openLink(paired);
      } catch (e) {
        console.error("connect for the list", e);
        if (e instanceof PlainError) {
          if (alive && mine === run) setProblem(e.message);
          return;
        }
        if (alive && mine === run) setStatus("offline");
        return;
      }
      if (!alive || mine !== run) {
        await l.close().catch(() => {});
        return;
      }
      link = l;
      unwatch = watchList(l, paired, (next) => {
        take(next);
        if (alive && mine === run) setStatus("live");
      });
      let out = await fetchList(l, paired);
      if (!alive || mine !== run) return;
      if (out.state === "live") take(out.list);
      setStatus(out.state);
      setNow(Date.now());
      if (out.state === "offline") {
        // Right after pairing, the Mac may not listen yet. Try once more.
        await new Promise((r) => setTimeout(r, retryMs));
        if (!alive || mine !== run) return;
        out = await fetchList(l, paired);
        if (!alive || mine !== run) return;
        if (out.state === "live") take(out.list);
        setStatus(out.state);
        setNow(Date.now());
      }
      await checkPush(l, latest.current, (sub) => pushed.current(sub)).catch((e) => console.error("check the push subscription", e));
    };

    const onVisible = () => {
      if (document.visibilityState === "visible") void start();
      else void stop();
    };

    void loadList()
      .catch(() => undefined)
      .then((raw) => {
        cached = readCache(raw);
        if (alive && cached) setList(cached);
        if (cached) void setBadge(cached.count);
        if (alive && document.visibilityState === "visible") void start();
      });
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      alive = false;
      document.removeEventListener("visibilitychange", onVisible);
      void stop();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [paired.deviceId]);

  return (
    <>
      {problem ? (
        <p className="err" role="alert">
          {problem}
        </p>
      ) : (
        <p className="muted status" role="status">
          {statusText(status, list, now)}
        </p>
      )}
      {list && <Rows list={list} now={now} />}
    </>
  );
}

// checkPush sends the Mac the push subscription when it is not the one the
// Mac knows.
async function checkPush(link: Link, paired: Paired, done: (sub: PushBody) => void) {
  const sub = await currentPush();
  if (!sub || samePush(paired.push, sub)) return;
  if (!(await sendPushUpdate(link, paired, sub))) return;
  await updatePush(paired.deviceId, sub);
  done(sub);
}

export function statusText(s: Status, list: ListSnapshot | undefined, now: number): string {
  const when = list ? `last updated ${updatedText(list.at, now)}` : "";
  switch (s) {
    case "loading":
      return list ? `Updating… ${when}` : "Asking your Mac…";
    case "live":
      return list ? `Updated ${updatedText(list.at, now)}` : "";
    case "none":
      return `honk on the Mac has not checked GitHub yet. ${when}`.trim();
    case "clock":
      return "The clocks of your phone and Mac differ, so honk cannot read the list. Set both to automatic time.";
    case "offline":
      return list ? `Mac offline, ${when}` : "Mac offline. No list is saved on this phone yet.";
  }
}

function Rows({ list, now }: { list: ListSnapshot; now: number }) {
  const lines = listLines(list, now);
  if (lines.length === 0) return <p className="empty">Nothing waits on you 🪿💤</p>;
  return (
    <ul className="prs">
      {lines.map((l, i) => (
        <LineItem key={i} line={l} />
      ))}
    </ul>
  );
}

function LineItem({ line }: { line: Line }) {
  switch (line.t) {
    case "section":
      return <li className="sec">{line.title}</li>;
    case "repo":
      return <li className="repo">{line.title}</li>;
    case "stack":
      return <li className={line.indent ? "stack in" : "stack"}>{line.title}</li>;
    case "pr": {
      const url = safeURL(line.row.url);
      const body = (
        <>
          <span className="ic">{line.icon}</span>
          <span className="tx">
            <span className="ti">{line.row.title}</span>
            <span className="su">
              {line.label} · {line.place}
            </span>
          </span>
          <span className="mk">
            {line.marks}
            {line.age && <span className="ag">{line.age}</span>}
          </span>
        </>
      );
      const cls = `pr in${line.indent}`;
      return <li className={cls}>{url ? <a href={url} target="_blank" rel="noreferrer">{body}</a> : <span className="pl">{body}</span>}</li>;
    }
  }
}
