import { jwtAuthenticator, type Authenticator } from "@nats-io/nats-core";
import { toBase64Url } from "./payload.ts";

// The NATS user of the Mac, as the pairing code gives it.
export type NatsUser = { user: string; jwt: string; seed: string };

// natsAuthenticator signs the server's challenge with the user seed.
export function natsAuthenticator(u: NatsUser): Authenticator {
  return jwtAuthenticator(u.jwt, new TextEncoder().encode(u.seed));
}

// inboxPrefix gives a new reply prefix under the subjects of the user. The
// random tail keeps each connection's replies apart.
export function inboxPrefix(user: string): string {
  return `honk.u.${user}._INBOX.` + toBase64Url(crypto.getRandomValues(new Uint8Array(9)));
}
