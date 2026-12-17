// The envelope of every NATS message, as natslink.go defines it. seal encrypts
// the whole JSON, so the type and the version are private too.
import { open, seal } from "../crypto/seal.ts";

export const envelopeVersion = 1;
// The Mac drops a message more than this far from its clock.
export const maxSkewMs = 2 * 60 * 1000;

export type Envelope = {
  v: number;
  ts: number; // Unix milliseconds
  type: string;
  body?: unknown;
};

// ClockError means the message time is outside the window, so the clocks differ.
export class ClockError extends Error {
  constructor() {
    super("message time is off");
    this.name = "ClockError";
  }
}

type Key = Uint8Array<ArrayBuffer>;

// now and nonce are for tests.
export async function sealEnvelope(
  key: Key,
  type: string,
  body?: unknown,
  opts: { now?: number; nonce?: Key } = {},
): Promise<Uint8Array<ArrayBuffer>> {
  const env: Envelope = { v: envelopeVersion, ts: opts.now ?? Date.now(), type };
  if (body !== undefined && body !== null) env.body = body;
  return seal(key, new TextEncoder().encode(JSON.stringify(env)), opts.nonce);
}

// openEnvelope rejects a box that does not open, has another version, or is
// more than maxSkewMs from now.
export async function openEnvelope(key: Key, box: Key, now: number = Date.now()): Promise<Envelope> {
  const env = JSON.parse(new TextDecoder().decode(await open(key, box))) as Envelope;
  if (typeof env !== "object" || env === null || typeof env.type !== "string") {
    throw new Error("bad envelope");
  }
  if (env.v !== envelopeVersion) throw new Error(`unknown version ${env.v}`);
  if (typeof env.ts !== "number" || Math.abs(now - env.ts) > maxSkewMs) {
    throw new ClockError();
  }
  return env;
}
