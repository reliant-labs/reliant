// Reliant's push notification worker. It does two things: shows a notification
// when a push message arrives, and opens its page when it is clicked.
//
// It must never touch how the app loads. It has no `fetch` handler and no
// cache, and it is registered for the scope /push-notifications/, where no page
// of the app lives, so it controls no page: even a mistake here cannot serve
// anyone a stale app.
//
// Plain script, never bundled: its URL must not change, or browsers that
// installed it would keep the old one. Browsers fetch it again by themselves (at
// most a day later, and whenever the app registers it), and a new version takes
// over at once.
//
// To retire it, REPLACE this file with one that ends itself; do not delete it, as
// browsers keep running a worker whose file is gone:
//
//   self.addEventListener("install", () => self.skipWaiting());
//   self.addEventListener("activate", (event) => event.waitUntil(
//     self.registration.pushManager.getSubscription()
//       .then((sub) => sub && sub.unsubscribe())
//       .then(() => self.registration.unregister())));

const HOME = "/inbox";
/** How long open windows have to answer. A browser lets a click open a window only for a moment after it. */
const ANSWER_MS = 400;

self.addEventListener("install", () => self.skipWaiting());

self.addEventListener("push", (event) => {
  let message = null;
  try {
    message = event.data.json();
  } catch {
    // Shown anyway, below.
  }
  const text = (value) => (typeof value === "string" && value !== "" ? value : undefined);
  event.waitUntil(
    silenced().then((silent) =>
      silent
        ? letGo()
        : // Shown whatever it held: Safari ends a subscription whose push shows nothing.
          self.registration.showNotification(text(message?.title) ?? "Something needs you in Reliant", {
            tag: text(message?.id),
            icon: "/icons/reliant-192.png",
            data: { path: appPath(message?.path) },
          }),
    ),
  );
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(open(appPath(event.notification.data?.path)));
});

/**
 * Whether the person these messages are for has left this browser, and it could
 * not be told so yet (src/lib/pushDevice.ts, `silenceWorker`, writes this).
 * If that state cannot be read, protect the previous person's messages too.
 */
function silenced() {
  return new Promise((resolve) => {
    const open = self.indexedDB.open("reliant-push", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("state");
    open.onerror = () => resolve(true);
    open.onsuccess = () => {
      try {
        const transaction = open.result.transaction("state");
        transaction.onabort = () => resolve(true);
        const read = transaction.objectStore("state").get("silent");
        read.onsuccess = () => resolve(read.result === true);
        read.onerror = () => resolve(true);
      } catch {
        resolve(true);
      } finally {
        open.result.close();
      }
    };
  }).catch(() => true);
}

/**
 * Shows nothing, and tries again what the page could not do: a subscription ends
 * with its registration. A browser may answer a push that showed nothing with a
 * notice of its own, which names only the site, or by ending the subscription.
 */
async function letGo() {
  try {
    await (await self.registration.pushManager.getSubscription())?.unsubscribe();
  } catch {
    // Unregistering, below, ends it too.
  }
  await self.registration.unregister().catch(() => {});
}

/** `path` if it is a path of this app, else the Inbox: a push never opens another site. */
function appPath(path) {
  if (typeof path !== "string" || !path.startsWith("/")) return HOME;
  try {
    const url = new URL(path, self.location.origin);
    return url.origin === self.location.origin ? url.pathname + url.search + url.hash : HOME;
  } catch {
    return HOME;
  }
}

/**
 * Open `path` in a window that is already open, if one says it may be used
 * (src/lib/pushLinks.ts decides: it has nothing unsaved), else in a new one. A
 * window that does not answer (an older build, a frozen tab) is left alone.
 */
async function open(path) {
  // No page is in this worker's scope, so every window is "uncontrolled".
  const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  const answers = await Promise.all(windows.map(async (client) => ({ client, answer: await ask(client, path) })));
  const chosen = answers.find((a) => a.answer === "showing") ?? answers.find((a) => a.answer === "free");
  if (!chosen) return self.clients.openWindow(path);
  if (chosen.answer === "free") chosen.client.postMessage({ type: "reliant:push-open", path });
  return chosen.client.focus();
}

function ask(client, path) {
  return new Promise((resolve) => {
    const { port1, port2 } = new MessageChannel();
    const timer = setTimeout(() => resolve(null), ANSWER_MS);
    port1.onmessage = (event) => {
      clearTimeout(timer);
      resolve(event.data);
    };
    client.postMessage({ type: "reliant:push-ask", path }, [port2]);
  });
}
