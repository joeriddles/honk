// The page's side of the list messages. phonelist.go has the Mac's side.
//   list         request. The reply is list with a snapshot, or list.none
//                when the Mac has not polled yet. A pull sends the body
//                {"refresh":true}: the Mac then polls GitHub first.
//   push.update  request with the new push subscription. The reply is
//                push.ok or push.error.
// The Mac also publishes a list on honk.u.<user>.d.<id>.list after each poll.
import { ClockError, openEnvelope, sealEnvelope } from "./envelope.ts";
import { readSnapshot, type ListSnapshot } from "./list.ts";
import type { Paired, PushBody } from "./store.ts";

// Link is the part of a NATS connection that the page uses.
export type Link = {
  request(subject: string, data: Uint8Array, timeoutMs: number): Promise<Uint8Array>;
  subscribe(subject: string, onData: (data: Uint8Array) => void): () => void;
  close(): Promise<void>;
  // closed tells that the connection is gone for good.
  closed?(): boolean;
};

export const requestTimeoutMs = 8_000;
// A pull waits for the Mac to poll GitHub. The Mac stops its wait at 20 s.
export const pullTimeoutMs = 25_000;

type Key = Uint8Array<ArrayBuffer>;
const asKey = (b: Uint8Array): Key => b as Key;

// What a refresh found. offline covers a Mac that is off, asleep or out of
// reach. The page keeps its cache in every state but live.
export type Outcome =
  | { state: "live"; list: ListSnapshot }
  | { state: "none" }
  | { state: "offline" }
  | { state: "clock" };

export const listSubject = (p: Paired): string => `${p.subject}.list`;

// fetchList sends the list request and opens the reply with the device key.
// With refresh, it asks the Mac to poll GitHub first and waits longer.
export async function fetchList(link: Link, p: Paired, refresh = false, timeoutMs = refresh ? pullTimeoutMs : requestTimeoutMs): Promise<Outcome> {
  try {
    const box = await sealEnvelope(p.key, "list", refresh ? { refresh: true } : undefined);
    const reply = await link.request(p.subject, box, timeoutMs);
    const env = await openEnvelope(p.key, asKey(reply));
    if (env.type === "list.none") return { state: "none" };
    if (env.type !== "list") return { state: "offline" };
    return { state: "live", list: readSnapshot(env.body) };
  } catch (e) {
    if (e instanceof ClockError) return { state: "clock" };
    return { state: "offline" };
  }
}

// watchList calls onList for each list that the Mac publishes after a poll.
// A message that does not open or read is dropped. It gives the func that
// stops the watch.
export function watchList(link: Link, p: Paired, onList: (l: ListSnapshot) => void): () => void {
  return link.subscribe(listSubject(p), (data) => {
    openEnvelope(p.key, asKey(data))
      .then((env) => env.type === "list" && onList(readSnapshot(env.body)))
      .catch(() => {});
  });
}

export const samePush = (a: PushBody | undefined, b: PushBody): boolean =>
  !!a && a.endpoint === b.endpoint && a.p256dh === b.p256dh && a.auth === b.auth;

// sendPushUpdate gives the Mac a new push subscription. It tells if the Mac
// accepted it.
export async function sendPushUpdate(link: Link, p: Paired, sub: PushBody, timeoutMs = requestTimeoutMs): Promise<boolean> {
  try {
    const box = await sealEnvelope(p.key, "push.update", sub);
    const reply = await link.request(p.subject, box, timeoutMs);
    return (await openEnvelope(p.key, asKey(reply))).type === "push.ok";
  } catch {
    return false;
  }
}

// withPush gives the paired record with a new push subscription, but only for
// the same device. A phone that forgot its pairing stays unpaired.
export const withPush = (old: Paired | undefined, deviceId: string, push: PushBody): Paired | undefined =>
  old && old.deviceId === deviceId ? { ...old, push } : old;
