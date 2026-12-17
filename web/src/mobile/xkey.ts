// The pair request is sealed with an xkey box, so the device key never
// shows in the pairing code. pair.go documents the framing:
//   - a NATS request on the pairing subject,
//   - the payload is the xkey box of the envelope, sealed to the code's x,
//   - the header pairFromHeader holds the phone's xkey public key.
// Every later message uses the AES key in envelope.ts.
import { createCurve } from "@nats-io/nkeys";
import type { KeyPair } from "@nats-io/nkeys";
import { envelopeVersion } from "./envelope.ts";
import { toBase64Url } from "./payload.ts";

export const pairFromHeader = "Honk-Xkey";

type Bytes = Uint8Array<ArrayBuffer>;

export type PairRequest = {
  box: Uint8Array;
  from: string; // the phone's xkey public key
  deviceKey: Bytes;
};

export type PairBody = { name: string; push: unknown };

// buildPairRequest makes the device key and the phone's xkey pair, and seals
// the request to x. The xkey pair is single use, and the function clears it.
// The options are for tests.
export function buildPairRequest(
  x: string,
  body: PairBody,
  opts: { now?: number; nonce?: Uint8Array; kp?: KeyPair; deviceKey?: Bytes } = {},
): PairRequest {
  const deviceKey = opts.deviceKey ?? crypto.getRandomValues(new Uint8Array(32));
  const kp = opts.kp ?? createCurve();
  try {
    const env = {
      v: envelopeVersion,
      ts: opts.now ?? Date.now(),
      type: "pair",
      body: { ...body, key: toBase64Url(deviceKey) },
    };
    const box = kp.seal(new TextEncoder().encode(JSON.stringify(env)), x, opts.nonce);
    return { box, from: kp.getPublicKey(), deviceKey };
  } finally {
    kp.clear();
  }
}
