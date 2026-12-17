// The service worker takes control, shows each push and saves its PRs for the page.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

const GITHUB = "https://github.com/";

// The page keeps the PR list in IndexedDB with idb-keyval, in the store that
// web/src/mobile/store.ts makes: database "honk", object store "kv", key "list".
// The worker writes the same place, without the library.
const DB = "honk";
const STORE = "kv";
const KEY = "list";
const MAX_ROWS = 200;

// readPush gives the fields of a push. A push that cannot be read still
// shows a notification, since iOS drops the subscription of a push that
// shows none.
function readPush(event) {
  let p = null;
  try {
    p = event.data ? event.data.json() : null;
  } catch {
    // Fall through to the defaults.
  }
  if (typeof p !== "object" || p === null) p = {};
  const count = Number.isInteger(p.count) && p.count > 0 ? p.count : 0;
  return {
    title: typeof p.title === "string" && p.title ? p.title : "honk",
    body: typeof p.body === "string" ? p.body : "",
    url: typeof p.url === "string" && p.url.startsWith(GITHUB) ? p.url : "",
    count,
    at: Number.isInteger(p.at) && p.at > 0 ? p.at : 0,
    prs: Array.isArray(p.prs) ? p.prs.filter(isRow).map(pickRow) : [],
  };
}

function isRow(r) {
  return (
    typeof r === "object" &&
    r !== null &&
    typeof r.repo === "string" &&
    Number.isInteger(r.number) &&
    typeof r.title === "string" &&
    typeof r.kind === "string" &&
    typeof r.url === "string" &&
    r.url.startsWith(GITHUB)
  );
}

const pickRow = (r) => ({ repo: r.repo, number: r.number, title: r.title, url: r.url, kind: r.kind });

// mergePush adds the PRs of a push to the cached list. A push holds only the
// new PRs and the total count, so the cached rows stay. A pushed row replaces
// the cached row of the same PR and goes first. A push older than the cache
// changes nothing, since the page refreshed after it.
function mergePush(cached, push) {
  const old = typeof cached === "object" && cached !== null && Array.isArray(cached.prs) ? cached : null;
  if (old && push.at > 0 && push.at < old.at) return old;
  const urls = new Set(push.prs.map((r) => r.url));
  const kept = old ? old.prs.filter((r) => !urls.has(r.url)) : [];
  return {
    v: 1,
    merged: true, // not a list from the Mac, so the page takes the next live list
    at: push.at || (old ? old.at : 0),
    count: push.count,
    group_by_repo: old ? old.group_by_repo === true : false,
    prs: [...push.prs, ...kept].slice(0, MAX_ROWS),
  };
}

// saveList reads and writes the cache in one transaction, so a write of the
// page cannot fall between the two.
function saveList(push) {
  return new Promise((resolve, reject) => {
    const req = indexedDB.open(DB);
    req.onupgradeneeded = () => req.result.createObjectStore(STORE);
    req.onerror = () => reject(req.error);
    req.onsuccess = () => {
      const db = req.result;
      try {
        const tx = db.transaction(STORE, "readwrite");
        const store = tx.objectStore(STORE);
        const get = store.get(KEY);
        get.onsuccess = () => store.put(mergePush(get.result, push), KEY);
        tx.oncomplete = () => {
          db.close();
          resolve();
        };
        tx.onerror = tx.onabort = () => {
          db.close();
          reject(tx.error);
        };
      } catch (e) {
        // A database without the store throws here.
        db.close();
        reject(e);
      }
    };
  });
}

// showPush runs every part, and a failed part does not stop the others.
async function showPush(event) {
  const push = readPush(event);
  const { title, body, url, count } = push;
  const notify = self.registration.showNotification(title, {
    body,
    icon: "icon-192.png",
    data: { url },
  });
  const save = push.prs.length > 0 || count > 0 ? saveList(push) : Promise.resolve();
  const badge = Promise.resolve().then(() => {
    if (count > 0 && "setAppBadge" in self.navigator) return self.navigator.setAppBadge(count);
  });
  const [shown] = await Promise.allSettled([notify, save, badge]);
  if (shown.status === "rejected") throw shown.reason;
}

self.addEventListener("push", (event) => event.waitUntil(showPush(event)));

// A tap opens one PR on GitHub. A batch has no URL, so a tap opens the app.
async function openFromTap(event) {
  const url = event.notification.data && event.notification.data.url;
  if (typeof url === "string" && url.startsWith(GITHUB)) {
    await self.clients.openWindow(url);
    return;
  }
  const open = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  const mine = open.find((c) => c.url.startsWith(self.registration.scope));
  if (mine) await mine.focus();
  else await self.clients.openWindow(self.registration.scope);
}

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(openFromTap(event));
});
