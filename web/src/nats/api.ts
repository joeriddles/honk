// What honk says about its NATS settings. It never says the creds.
export type NatsStatus = {
  url: string;
  defaultUrl: string;
  user?: string; // set when honk has creds
  connected: boolean;
  error?: string;
};

async function answer(r: Response): Promise<NatsStatus> {
  if (!r.ok) throw new Error((await r.text()).trim() || `honk answered ${r.status}`);
  return r.json();
}

export const fetchNats = async (): Promise<NatsStatus> => answer(await fetch("/api/nats"));

// saveNats stores the URL and, when creds is not empty, the creds. With empty
// creds, honk keeps the creds it has.
export const saveNats = async (url: string, creds: string): Promise<NatsStatus> =>
  answer(
    await fetch("/api/nats", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ url, creds }),
    }),
  );

export const removeNats = async (): Promise<NatsStatus> => answer(await fetch("/api/nats", { method: "DELETE" }));
