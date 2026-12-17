// The device id, key and NATS user live in IndexedDB, since the service
// worker needs them too.
import { createStore, del, get, set, update } from "idb-keyval";
import { withPush } from "./listlink.ts";
import type { ListSnapshot } from "./list.ts";

// The push subscription as the Mac stores it.
export type PushBody = { endpoint: string; p256dh: string; auth: string };

export type Paired = {
  deviceId: string;
  key: Uint8Array<ArrayBuffer>;
  natsURL: string;
  user: string; // the NATS user name of the Mac
  jwt: string; // the NATS user JWT
  seed: string; // the NATS user seed
  subject: string; // honk.u.<user>.d.<device id>
  name: string;
  pairedAt: number;
  push?: PushBody; // the subscription that the Mac knows
};

const db = createStore("honk", "kv");

export const loadPaired = (): Promise<Paired | undefined> => get<Paired>("paired", db);
// updatePush saves a new push subscription in one transaction, and only if
// the stored pairing is still this device's.
export const updatePush = (deviceId: string, push: PushBody): Promise<void> =>
  update<Paired | undefined>("paired", (old) => withPush(old, deviceId, push), db);
export const savePaired = (p: Paired): Promise<void> => set("paired", p, db);
export const clearPaired = (): Promise<void> => del("paired", db);

// The PR list cache. The service worker writes the same key, as sw.js says.
export const loadList = (): Promise<ListSnapshot | undefined> => get<ListSnapshot>("list", db);
export const saveList = (l: ListSnapshot): Promise<void> => set("list", l, db);
export const clearList = (): Promise<void> => del("list", db);
