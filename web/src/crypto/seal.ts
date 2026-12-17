// AES-256-GCM with the layout of seal and open in devices.go on the Mac:
// box = 12-byte nonce || ciphertext || 16-byte tag.

const nonceSize = 12;

function importKey(key: Uint8Array<ArrayBuffer>, use: KeyUsage): Promise<CryptoKey> {
  if (key.length !== 32) throw new Error(`key is ${key.length} bytes, want 32`);
  return crypto.subtle.importKey("raw", key, "AES-GCM", false, [use]);
}

// The nonce argument is for tests. Leave it out: a nonce must never repeat for one key.
export async function seal(
  key: Uint8Array<ArrayBuffer>,
  msg: Uint8Array<ArrayBuffer>,
  nonce: Uint8Array<ArrayBuffer> = crypto.getRandomValues(new Uint8Array(nonceSize)),
): Promise<Uint8Array<ArrayBuffer>> {
  const k = await importKey(key, "encrypt");
  const ct = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-GCM", iv: nonce }, k, msg));
  const box = new Uint8Array(nonce.length + ct.length);
  box.set(nonce);
  box.set(ct, nonce.length);
  return box;
}

// open rejects a box that was changed or sealed with another key.
export async function open(
  key: Uint8Array<ArrayBuffer>,
  box: Uint8Array<ArrayBuffer>,
): Promise<Uint8Array<ArrayBuffer>> {
  if (box.length < nonceSize + 16) throw new Error("box too short");
  const k = await importKey(key, "decrypt");
  const pt = await crypto.subtle.decrypt(
    { name: "AES-GCM", iv: box.subarray(0, nonceSize) },
    k,
    box.subarray(nonceSize),
  );
  return new Uint8Array(pt);
}
