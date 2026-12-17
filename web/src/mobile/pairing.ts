import { headers, wsconnect } from "@nats-io/nats-core";
import { openEnvelope } from "./envelope.ts";
import { deviceSubject, fromBase64Url, type PairingPayload } from "./payload.ts";
import { inboxPrefix, natsAuthenticator } from "./natsauth.ts";
import { PlainError } from "./errors.ts";
import type { Link } from "./listlink.ts";
import { buildPairRequest, pairFromHeader } from "./xkey.ts";
import { savePaired, type Paired, type PushBody } from "./store.ts";
import { sameBytes, withTimeout } from "./util.ts";

// The Mac answers a good pair request with this envelope type, sealed with
// the device key that the phone made.
export const pairOkType = "pair.ok";

const swMessage = "The app's service worker did not start. Close and reopen honk.";

// readyWorker waits for the service worker, but not forever.
export function readyWorker(): Promise<ServiceWorkerRegistration> {
  return withTimeout(navigator.serviceWorker.ready, 10_000, swMessage);
}

// unsubscribePush drops this phone's push subscription, if it has one.
export async function unsubscribePush(): Promise<void> {
  const reg = await navigator.serviceWorker.getRegistration();
  await (await reg?.pushManager.getSubscription())?.unsubscribe();
}

// currentPush gives this phone's push subscription, or null when it has none.
export async function currentPush(): Promise<PushBody | null> {
  const sub = await (await readyWorker()).pushManager.getSubscription();
  return sub ? pushBody(sub) : null;
}

// openLink connects the page to NATS for the list. It reconnects on its own
// while the page is open.
export async function openLink(p: Paired): Promise<Link> {
  if (!p.jwt || !p.seed || !p.user) throw new PlainError("This pairing has no NATS user, so it cannot reach your Mac. Forget this pairing below, then pair again.");
  const nc = await wsconnect({
    servers: p.natsURL,
    authenticator: natsAuthenticator(p),
    inboxPrefix: inboxPrefix(p.user),
    name: "honk-pwa",
  });
  return {
    request: async (subject, data, timeout) => (await nc.request(subject, data, { timeout })).data,
    subscribe: (subject, onData) => {
      const sub = nc.subscribe(subject, {
        callback: (err, msg) => {
          if (!err) onData(msg.data);
        },
      });
      return () => sub.unsubscribe();
    },
    close: () => nc.close().then(() => {}),
    closed: () => nc.isClosed(),
  };
}


export function pushBody(sub: PushSubscription): PushBody {
  const j = sub.toJSON();
  const { p256dh, auth } = j.keys ?? {};
  if (!j.endpoint || !p256dh || !auth) throw new PlainError("The push subscription is incomplete. Try again.");
  return { endpoint: j.endpoint, p256dh, auth };
}

export async function subscribePush(p: PairingPayload): Promise<PushSubscription> {
  const reg = await readyWorker();
  const key = fromBase64Url(p.p);
  // A subscription made with another VAPID key makes subscribe() throw.
  const old = await reg.pushManager.getSubscription();
  if (old && !sameBytes(old.options.applicationServerKey, key)) await old.unsubscribe();
  return reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
}

// pair sends the subscription and a new device key on the pairing subject,
// sealed to the code's xkey, and waits for pair.ok.
// It stores the device when the Mac accepts.
export async function pair(p: PairingPayload, sub: PushSubscription, name: string): Promise<Paired> {
  const { box, from, deviceKey: key } = buildPairRequest(p.x, { name, push: pushBody(sub) });
  const hdrs = headers();
  hdrs.set(pairFromHeader, from);
  const nc = await wsconnect({
    servers: p.u,
    authenticator: natsAuthenticator({ user: p.n, jwt: p.j, seed: p.e }),
    inboxPrefix: inboxPrefix(p.n),
    name: "honk-pwa",
    reconnect: false,
  });
  try {
    const reply = await nc.request(p.s, box, { timeout: 15_000, headers: hdrs });
    const env = await openEnvelope(key, reply.data as Uint8Array<ArrayBuffer>);
    if (env.type !== pairOkType) throw new PlainError("The Mac did not accept the pairing.");
  } finally {
    await nc.close().catch(() => {});
  }
  const paired: Paired = {
    deviceId: p.d,
    key,
    natsURL: p.u,
    user: p.n,
    jwt: p.j,
    seed: p.e,
    subject: deviceSubject(p.n, p.d),
    name,
    pairedAt: Date.now(),
    push: pushBody(sub),
  };
  await savePaired(paired);
  return paired;
}
