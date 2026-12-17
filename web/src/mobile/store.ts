// The device id, key and NATS details live in IndexedDB, since the service
// worker needs them too.
import { createStore, del, get, set } from "idb-keyval";

export type Paired = {
  deviceId: string;
  key: Uint8Array<ArrayBuffer>;
  natsURL: string;
  subject: string; // honk.d.<device id>
  name: string;
  pairedAt: number;
};

const db = createStore("honk", "kv");

export const loadPaired = (): Promise<Paired | undefined> => get<Paired>("paired", db);
export const savePaired = (p: Paired): Promise<void> => set("paired", p, db);
export const clearPaired = (): Promise<void> => del("paired", db);
