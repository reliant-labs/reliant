/**
 * What `app://bundle/_forge/changes.json` answers: the Forge Changes settings
 * the web app's origin serves, so the desktop app reads the same ones.
 *
 * The renderer cannot fetch that file itself (the origin sends no
 * Access-Control-Allow-Origin), and it never chooses what is fetched: the URL is
 * this build's web origin plus one fixed path, sent with no cookies or
 * credentials and no header or body of the renderer's.
 *
 * Anything short of a small JSON document in time is a 404, which the renderer
 * reads as "no settings": every change keeps its default, with no error.
 *
 * These settings only decide what a page shows. They are not access control.
 */

const SNAPSHOT_PATH = "/_forge/changes.json";

/** Under the renderer's own bound (changesStore.ts CHANGES_LOAD_TIMEOUT_MS, 3 s), so it gets an answer. */
const FETCH_TIMEOUT_MS = 2500;

/** Far above a real document, which holds only the changes the web app declares public. */
const MAX_SNAPSHOT_BYTES = 1024 * 1024;

/** The endpoints that say which deployment the app is talking to. */
const DEPLOYMENT_KEYS = ["API_URL", "CONTROL_PLANE_API_URL"];

function originOf(value) {
  try {
    return new URL(value).origin;
  } catch {
    return "";
  }
}

/**
 * The web app's origin this build belongs to, or "" for none.
 *
 * Only a build with a release document has one: its APP_URL. And only while
 * the app still talks to that release's APIs: one re-targeted at another
 * server (RELIANT_API_URL, a local stack, a self-hosted install) is not part
 * of that deployment and asks it nothing.
 *
 * @param {Record<string, string>} release - loadReleaseRendererConfig()
 * @param {Record<string, string>} resolved - resolveRendererConfig(): what the renderer is served
 * @returns {string} an https origin, or ""
 */
function changesOrigin(release, resolved) {
  if (DEPLOYMENT_KEYS.some((key) => originOf(resolved[key]) !== originOf(release[key]))) return "";
  const origin = originOf(release.APP_URL);
  return origin.startsWith("https://") ? origin : "";
}

/** The response's body as bytes, or null once it passes `maxBytes`. */
async function readAtMost(response, maxBytes) {
  const chunks = [];
  let size = 0;
  for await (const chunk of response.body) {
    size += chunk.byteLength;
    if (size > maxBytes) return null;
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

async function download(url, fetchImpl, signal, maxBytes) {
  const response = await fetchImpl(url, { method: "GET", credentials: "omit", redirect: "error", signal });
  if (response.status !== 200 || !/^application\/json\b/i.test(response.headers.get("content-type") || "")) {
    return null;
  }
  return readAtMost(response, maxBytes);
}

function noSnapshot() {
  return new Response("Not found", { status: 404, headers: { "content-type": "text/plain" } });
}

/**
 * The answer to one snapshot request. Never rejects.
 *
 * @param {{ origin: () => string,
 *           fetch: typeof fetch,
 *           log: { info: Function },
 *           timeoutMs?: number,
 *           maxBytes?: number }} deps - origin is asked per request
 *   (changesOrigin over the endpoints as they are then).
 * @returns {() => Promise<Response>}
 */
function createChangesHandler({ origin, fetch: fetchImpl, log, timeoutMs = FETCH_TIMEOUT_MS, maxBytes = MAX_SNAPSHOT_BYTES }) {
  return async () => {
    let timer;
    try {
      const from = origin();
      if (!from) return noSnapshot();
      const controller = new AbortController();
      // Raced as well as aborted: a body that stops arriving must not hold
      // the answer, whatever the fetch does with an abort.
      const deadline = new Promise((_resolve, reject) => {
        timer = setTimeout(() => {
          controller.abort();
          reject(new Error(`no answer within ${timeoutMs} ms`));
        }, timeoutMs);
      });
      const body = await Promise.race([download(`${from}${SNAPSHOT_PATH}`, fetchImpl, controller.signal, maxBytes), deadline]);
      if (!body) {
        controller.abort();
        return noSnapshot();
      }
      return new Response(body, { status: 200, headers: { "content-type": "application/json", "cache-control": "no-store" } });
    } catch (err) {
      // Offline is ordinary: every change keeps its default.
      log.info("[Changes] no settings:", err && err.message);
      return noSnapshot();
    } finally {
      clearTimeout(timer);
    }
  };
}

module.exports = {
  FETCH_TIMEOUT_MS,
  MAX_SNAPSHOT_BYTES,
  SNAPSHOT_PATH,
  changesOrigin,
  createChangesHandler,
};
