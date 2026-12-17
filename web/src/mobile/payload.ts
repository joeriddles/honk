// The pairing payload is the text in QR 2. The "Type a code" path takes the
// same text. The Mac builds it in pair-a-phone, and parsePayload checks it.
//
// Format: "honk1." + base64url(JSON), no padding. The JSON has these fields:
//   v  1
//   u  the NATS WebSocket URL, ws:// or wss://
//   s  the pairing subject, "honk.u.<n>.pair.<token>"
//   d  the device id, base64url
//   x  the xkey public key of this code, "X" + 55 base32 characters
//   p  the VAPID public key, base64url, 65 bytes (an uncompressed P-256 point)
//   n  the NATS user name of the Mac: lowercase letters, digits and "-"
//   j  the NATS user JWT
//   e  the NATS user seed, "SU" + 56 base32 characters
// The code holds the NATS user of the Mac, so the phone can connect. It holds
// no device key. The phone makes the device key and seals it to x (see
// xkey.ts). The device subject is "honk.u.<n>.d." + d. The user may publish
// and subscribe only under "honk.u.<n>.".

export type PairingPayload = {
  v: 1;
  u: string;
  s: string;
  d: string;
  x: string;
  p: string;
  n: string;
  j: string;
  e: string;
};

export const payloadPrefix = "honk1.";

// userPrefix starts every subject of one NATS user.
export const userPrefix = (user: string): string => `honk.u.${user}`;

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

export function deviceSubject(user: string, id: string): string {
  return `${userPrefix(user)}.d.${id}`;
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
  const n = str("n");
  if (!/^[a-z0-9-]{1,63}$/.test(n)) throw new Error("The pairing code has a bad user name.");
  const s = str("s");
  const pairPrefix = `${userPrefix(n)}.pair.`;
  if (!s.startsWith(pairPrefix) || !/^[A-Za-z0-9_.-]+$/.test(s) || s.length === pairPrefix.length) {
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
  const j = str("j");
  if (!/^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/.test(j) || j.length > 4096) {
    throw new Error("The pairing code has a bad NATS user.");
  }
  const e = str("e");
  if (!/^SU[A-Z2-7]{56}$/.test(e)) throw new Error("The pairing code has a bad NATS key.");
  return { v: 1, u, s, d, x, p, n, j, e };
}
