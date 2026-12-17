import { useEffect, useState } from "react";
import { fetchNats, removeNats, saveNats, type NatsStatus } from "./api.ts";

const msg = (e: unknown) => String(e instanceof Error ? e.message : e);

export default function NatsApp() {
  const [status, setStatus] = useState<NatsStatus | null>(null);
  const [url, setUrl] = useState("");
  const [creds, setCreds] = useState("");
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    fetchNats()
      .then((s) => {
        setStatus(s);
        setUrl(s.url);
      })
      .catch((e) => setError(msg(e)));
  }, []);

  const run = async (fn: () => Promise<NatsStatus>, done: string) => {
    setBusy(true);
    setError("");
    setNote("");
    try {
      const s = await fn();
      setStatus(s);
      setUrl(s.url);
      setCreds("");
      setNote(done);
    } catch (e) {
      setError(msg(e));
    } finally {
      setBusy(false);
    }
  };

  const pick = async (file: File | undefined) => {
    if (!file) return;
    setError("");
    try {
      setCreds(await file.text());
    } catch (e) {
      setError(msg(e));
    }
  };

  if (!status) return <main className="pair"><p>{error || "Loading…"}</p></main>;
  return (
    <main className="pair">
      <h1>NATS</h1>
      <p>
        The phone link needs a NATS user. Ask whoever runs your honk NATS account for a user. They send you a creds file. Import it here. The user name uses lowercase letters, digits and -. honk keeps it in
        the macOS Keychain.
      </p>
      <section>
        <h2>Creds</h2>
        {status.user ? (
          <p className="ok">
            honk has creds for the user <strong>{status.user}</strong>. The link is {status.connected ? "open" : "closed"}.
            honk opens it when you pair a phone or when a phone is paired.
          </p>
        ) : (
          <p>honk has no creds yet.</p>
        )}
        {status.error && <p className="bad">{status.error}</p>}
        <p>
          <label>
            Creds file <input type="file" onChange={(e) => pick(e.target.files?.[0])} disabled={busy} />
          </label>
        </p>
        <p>Or paste the content of the file:</p>
        <textarea
          className="code"
          rows={6}
          value={creds}
          onChange={(e) => setCreds(e.target.value)}
          placeholder="-----BEGIN NATS USER JWT-----"
          autoCapitalize="off"
          autoCorrect="off"
          spellCheck={false}
        />
      </section>
      <section>
        <h2>Server</h2>
        <p>
          <input
            type="text"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder={status.defaultUrl}
            size={34}
            spellCheck={false}
          />
        </p>
        <p className="muted">The default is {status.defaultUrl}. honk gives the phone the wss:// address of this server.</p>
        <button disabled={busy || (creds.trim() === "" && !status.user)} onClick={() => run(() => saveNats(url, creds), "Saved.")}>
          {creds.trim() === "" && status.user ? "Save the server" : "Import"}
        </button>{" "}
        {status.user && (
          <button disabled={busy} onClick={() => run(removeNats, "honk removed the creds and closed the link.")}>
            Remove creds
          </button>
        )}
        {error && <p className="bad">{error}</p>}
        {note && <p className="ok">{note}</p>}
        <p className="muted">
          A new user or a new server needs a new pairing. Phones that paired with the old user must pair again.
        </p>
        <p className="muted">
          Unpairing a phone removes it from honk. It does not revoke the NATS user. For a lost phone, ask for the user to be
          revoked, then import the new creds.
        </p>
      </section>
    </main>
  );
}
