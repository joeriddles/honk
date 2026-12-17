// The pairing payload is the text in QR 2. The "Type a code" path takes the
// same text. The Mac builds it in pair-a-phone, and parsePayload checks it.
//
// Format: "honk1." + base64url(JSON), no padding. The JSON has these fields:
//   v  1
//   u  the NATS WebSocket URL, ws:// or wss://
//   s  the pairing subject, "honk.pair.<token>"
//   d  the device id, base64url
//   x  the xkey public key of this code, "X" + 55 base32 characters
//   p  the VAPID public key, base64url, 65 bytes (an uncompressed P-256 point)
// The code holds no secret. The phone makes the device key and seals it to x
// (see xkey.ts). The device subject is "honk.d." + d. The shared NATS creds
// are not in the payload, since the PWA bundles them.

export type PairingPayload = {
  v: 1;
  u: string;
  s: string;
  d: string;
  x: string;
  p: string;
};

export const payloadPrefix = "honk1.";
export const pairSubjectPrefix = "honk.pair.";
export const deviceSubjectPrefix = "honk.d.";

const b64url = /^[A-Za-z0-9_-]+$/;

export function fromBase64Url(s: string): Uint8Array<ArrayBuffer> {
  if (!b64url.test(s)) throw new Error("not base64url");
  const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(bin, (c) => c.charCodeAt(0));
}

export function toBase64Url(b: Uint8Array): string {
  let bin = "";
  for (const x of b) bin += String.fromCharCode(x);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export function deviceSubject(id: string): string {
  return deviceSubjectPrefix + id;
}

export function encodePayload(p: PairingPayload): string {
  return payloadPrefix + toBase64Url(new TextEncoder().encode(JSON.stringify(p)));
}

// validServerURL needs wss://, except ws:// to this machine for local tests.
// It refuses a user name or password in the URL.
export function validServerURL(u: string): boolean {
  let url: URL;
  try {
    url = new URL(u);
  } catch {
    return false;
  }
  if (url.username || url.password || !url.hostname) return false;
  if (url.protocol === "wss:") return true;
  return url.protocol === "ws:" && (url.hostname === "localhost" || url.hostname === "127.0.0.1");
}

// parsePayload throws an Error with a plain message the page can show.
// It ignores white space, so a typed code may have spaces or line breaks.
export function parsePayload(text: string): PairingPayload {
  const code = text.replace(/\s+/g, "");
  if (!code.startsWith(payloadPrefix)) throw new Error("This is not a honk pairing code.");
  let raw: unknown;
  try {
    raw = JSON.parse(new TextDecoder().decode(fromBase64Url(code.slice(payloadPrefix.length))));
  } catch {
    throw new Error("The pairing code is damaged.");
  }
  if (typeof raw !== "object" || raw === null) throw new Error("The pairing code is damaged.");
  const o = raw as Record<string, unknown>;
  if (o.v !== 1) throw new Error("This pairing code needs a newer honk.");
  const str = (f: string): string => {
    const x = o[f];
    if (typeof x !== "string" || x === "") throw new Error(`The pairing code has no "${f}" field.`);
    return x;
  };
  const u = str("u");
  if (!validServerURL(u)) throw new Error("The pairing code has a bad server address.");
  const s = str("s");
  if (!s.startsWith(pairSubjectPrefix) || !/^[A-Za-z0-9_.-]+$/.test(s) || s.length === pairSubjectPrefix.length) {
    throw new Error("The pairing code has a bad subject.");
  }
  const d = str("d");
  if (!/^[A-Za-z0-9_-]{1,64}$/.test(d)) throw new Error("The pairing code has a bad device id.");
  const x = str("x");
  if (!/^X[A-Z2-7]{55}$/.test(x)) throw new Error("The pairing code has a bad key.");
  const p = str("p");
  try {
    const pub = fromBase64Url(p);
    if (pub.length !== 65 || pub[0] !== 4) throw 0;
  } catch {
    throw new Error("The pairing code has a bad push key.");
  }
  return { v: 1, u, s, d, x, p };
}
