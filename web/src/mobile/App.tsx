import { useEffect, useRef, useState } from "react";
import { setBadge } from "./list.ts";
import { explain } from "./errors.ts";
import { deviceName, isIos, startStep, type Step } from "./flow.ts";
import { pair, subscribePush, unsubscribePush } from "./pairing.ts";
import { parsePayload, type PairingPayload } from "./payload.ts";
import { PrList } from "./PrList.tsx";
import { Scanner } from "./Scanner.tsx";
import { clearList, clearPaired, loadPaired, type Paired } from "./store.ts";
import "./mobile.css";

type Nav = Navigator & { standalone?: boolean };
type InstallPrompt = Event & { prompt: () => Promise<unknown> };

// Older iOS does not match display-mode: standalone, so the page also reads navigator.standalone.
function installed(): boolean {
  return window.matchMedia("(display-mode: standalone)").matches || (navigator as Nav).standalone === true;
}

const supported = () => "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
const permission = (): NotificationPermission => ("Notification" in window ? Notification.permission : "default");

export function App() {
  const ios = isIos(navigator.userAgent, navigator.maxTouchPoints);
  const [step, setStep] = useState<Step | undefined>();
  const [paired, setPaired] = useState<Paired | undefined>();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [typing, setTyping] = useState(false);
  const [code, setCode] = useState("");
  const [pending, setPending] = useState<PairingPayload | undefined>();
  const [installPrompt, setInstallPrompt] = useState<InstallPrompt>();
  const lock = useRef(false);

  const env = (p: boolean) => ({
    supported: supported(),
    ios,
    installed: installed(),
    permission: permission(),
    paired: p,
  });

  useEffect(() => {
    loadPaired()
      .catch((e) => {
        console.error("load the pairing", e);
        setNotice("The phone's storage failed, so honk cannot tell if this phone is paired.");
        return undefined;
      })
      .then((p) => {
        setPaired(p);
        setStep(startStep(env(!!p)));
      });
    const on = (e: Event) => {
      e.preventDefault();
      setInstallPrompt(e as InstallPrompt);
    };
    window.addEventListener("beforeinstallprompt", on);
    return () => window.removeEventListener("beforeinstallprompt", on);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // guard runs one action at a time, so a double tap does nothing.
  const guard = async (label: string, fn: () => Promise<void>) => {
    if (lock.current) return;
    lock.current = true;
    setBusy(label);
    try {
      await fn();
    } finally {
      lock.current = false;
      setBusy("");
    }
  };

  const enable = () =>
    guard("Asking for permission…", async () => {
      setError("");
      const perm = await Notification.requestPermission();
      setStep(perm === "granted" ? "scan" : perm === "denied" ? "denied" : "enable");
    });

  // run subscribes, then sends the subscription. A failure keeps the payload,
  // so the Pair button can retry from a tap.
  const run = (payload: PairingPayload) =>
    guard("Pairing with your Mac…", async () => {
      setError("");
      setPending(payload);
      try {
        const sub = await subscribePush(payload);
        const p = await pair(payload, sub, deviceName(navigator.userAgent, ios));
        setPaired(p);
        setPending(undefined);
        setStep("paired");
      } catch (e) {
        console.error("pair", e);
        setError(explain(e).message);
      }
    });

  // accept returns false for a bad code, so the scanner goes on.
  const accept = (text: string): boolean => {
    let payload: PairingPayload;
    try {
      payload = parsePayload(text);
    } catch (e) {
      setError((e as Error).message);
      return false;
    }
    void run(payload);
    return true;
  };

  const unpairHere = () =>
    guard("", async () => {
      await unsubscribePush().catch((e) => console.error("unsubscribe", e));
      await clearPaired();
      // The list unmounts first, so a late save cannot bring the cache back.
      setPaired(undefined);
      await clearList().catch(() => {});
      void setBadge(0);
      setStep(startStep(env(false)));
    });

  const retry = () => pending && run(pending);
  const rescan = () => {
    setPending(undefined);
    setError("");
  };

  return (
    <main className="m">
      <h1>
        <svg className="goose" viewBox="0 0 64 64" aria-hidden="true">
          <clipPath id="goose-tile">
            <rect width="64" height="64" rx="12" />
          </clipPath>
          <g clipPath="url(#goose-tile)">
            <path fill="#446ac4" d="M0 0h64v64H0z" />
            <path fill="#fff9ef" d="M21 19C25 9 48-7 64 7V51Q60 59 59 64H37C42 54 59 42 54 34Q50 28 43 33Q36 38 25 39Z" />
            <path fill="#ff721f" d="M21 19 3.5 22Q-1 24 3 26.5L20 30 8 43Q6 47 10.5 46L25.5 39 29 29Z" />
            <circle cx="32" cy="18" r="3.6" fill="#171415" />
          </g>
        </svg>
        honk
      </h1>
      {step === undefined && <p className="muted">Loading…</p>}
      {notice && <p className="muted">{notice}</p>}

      {step === "unsupported" && <p>This browser cannot receive honks. Try Chrome, or Safari on iOS 16.4 or later.</p>}

      {step === "install" && (
        <>
          <p>Add honk to your Home Screen first. Then open it from there.</p>
          <ol>
            <li>Tap the Share button in Safari.</li>
            <li>Tap Add to Home Screen.</li>
            <li>Tap Add, then open honk from the Home Screen.</li>
          </ol>
        </>
      )}

      {step === "enable" && (
        <>
          <p>Allow notifications, so honk can honk at you.</p>
          <button onClick={enable} disabled={!!busy}>
            Enable honks
          </button>
          {installPrompt && !installed() && (
            <p>
              <button className="link" onClick={() => installPrompt.prompt()}>
                Install honk (optional)
              </button>
            </p>
          )}
        </>
      )}

      {step === "denied" && (
        <p>
          Notifications are blocked. Allow them for honk in your {ios ? "Settings, then Notifications" : "browser's site settings"}, then
          reload this page.
        </p>
      )}

      {step === "scan" && (
        <>
          <p>
            Ready to pair. On your Mac, choose Settings…, click Pair a phone…, then New code. Scan the second QR code. The Mac also shows the
            code as text next to the QR. Copy it there and it reaches this phone through Universal Clipboard. Then paste it here.
          </p>
          {!pending && !typing && (
            <Scanner
              onCode={accept}
              onError={(m) => {
                setError(m);
                setTyping(true);
              }}
            />
          )}
          {!pending && typing && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                if (code.trim() && !busy) accept(code);
              }}
            >
              <textarea
                value={code}
                onChange={(e) => setCode(e.target.value)}
                rows={4}
                placeholder="honk1.…"
                autoCapitalize="off"
                autoCorrect="off"
                spellCheck={false}
              />
              <button type="submit" disabled={!code.trim() || !!busy}>
                Pair
              </button>
            </form>
          )}
          {!pending && !busy && (
            <p>
              <button
                className="link"
                onClick={() => {
                  setTyping(!typing);
                  setError("");
                }}
              >
                {typing ? "Scan the code" : "Paste a code"}
              </button>
            </p>
          )}
          {pending && (
            <p>
              <button onClick={retry} disabled={!!busy}>
                Pair
              </button>{" "}
              <button className="link" onClick={rescan} disabled={!!busy}>
                Scan another code
              </button>
            </p>
          )}
          {busy && <p className="muted">{busy}</p>}
        </>
      )}

      {step === "paired" && paired && (
        <>
          <PrList paired={paired} onPush={(push) => setPaired((p) => p && { ...p, push })} />
          <p className="muted foot">
            Paired with your Mac as {paired.name}.{" "}
            <button className="link" onClick={unpairHere} disabled={!!busy}>
              Forget this pairing on the phone
            </button>
          </p>
        </>
      )}

      {error && <p className="err">{error}</p>}
    </main>
  );
}
