// The service worker takes control and shows each push. Caching comes later.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (event) => event.waitUntil(self.clients.claim()));

const GITHUB = "https://github.com/";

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
  };
}

async function showPush(event) {
  const { title, body, url, count } = readPush(event);
  await self.registration.showNotification(title, {
    body,
    icon: "icon-192.png",
    data: { url },
  });
  if (count > 0 && "setAppBadge" in self.navigator) {
    await self.navigator.setAppBadge(count).catch(() => {});
  }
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
