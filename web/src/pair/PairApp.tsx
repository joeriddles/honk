import { useEffect, useState } from "react";
import { Qr } from "./Qr.tsx";
import { countdown, fetchStatus, newCode, type PairStatus } from "./status.ts";

export default function PairApp() {
  const [status, setStatus] = useState<PairStatus | null>(null);
  const [code, setCode] = useState("");
  const [error, setError] = useState("");
  const [now, setNow] = useState(Date.now());
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    let live = true;
    const poll = async () => {
      try {
        const s = await fetchStatus();
        if (live) setStatus(s);
      } catch (e) {
        if (live) setError(String(e instanceof Error ? e.message : e));
      }
      if (live) setNow(Date.now());
    };
    poll();
    const id = setInterval(poll, 1000);
    return () => {
      live = false;
      clearInterval(id);
    };
  }, []);

  const start = async () => {
    setError("");
    setCopied(false);
    try {
      setCode((await newCode()).code);
      setStatus(await fetchStatus());
    } catch (e) {
      setCode("");
      setError(String(e instanceof Error ? e.message : e));
    }
  };

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(code);
      setCopied(true);
    } catch {
      setError("The browser did not copy the code. Select it and copy it by hand.");
    }
  };

  if (!status) return <main className="pair"><p>{error || "Loading…"}</p></main>;
  if (!status.account) {
    return (
      <main className="pair">
        <h1>Pair a phone</h1>
        <p>
          honk has no NATS creds, so it cannot pair a phone. Import your creds file in{" "}
          <a href="/nats">NATS</a> settings. Ask whoever runs your honk NATS account for a user.
        </p>
      </main>
    );
  }

  const waiting = status.state === "waiting" && code !== "";
  const left = (status.expires ?? 0) - now;
  return (
    <main className="pair">
      <h1>Pair a phone</h1>
      <section>
        <h2>1. Install honk on the phone</h2>
        <p>Scan this code with the phone camera. Open the page in Safari, tap Share, then Add to Home Screen.</p>
        <Qr text={status.pagesUrl} label="QR code of the honk app address" />
        <p className="muted">{status.pagesUrl}</p>
        <p>Open honk from the Home Screen and turn on honks. Wait for it to say Ready to pair.</p>
      </section>
      <section>
        <h2>2. Pair</h2>
        <p>When the phone says Ready to pair, press New code. The code works for 2 minutes.</p>
        <button onClick={start}>New code</button>
        {error && <p className="bad">{error}</p>}
        {waiting && (
          <>
            <Qr text={code} label="QR code that pairs the phone" big />
            <p>Scan it with the honk app on the phone. Or copy the code below and tap Paste a code in the app.</p>
            <textarea className="code" readOnly value={code} rows={6} onFocus={(e) => e.currentTarget.select()} />
            <button onClick={copy}>{copied ? "Copied" : "Copy"}</button>
            <p className="muted">Time left: {countdown(left)}</p>
          </>
        )}
        {code !== "" && status.state === "done" && (
          <p className="ok">
            Done. Paired {status.name || "the phone"}. You can unpair it in <a href="/settings">Settings</a>, Phones. Unpairing removes the phone from honk but does not revoke the NATS user.
          </p>
        )}
        {code !== "" && status.state === "expired" && <p className="bad">The code ran out. Press New code.</p>}
      </section>
    </main>
  );
}
