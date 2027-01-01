// app://bundle/_forge/changes.json (src/changes-snapshot.js): the web app's
// Forge Changes settings, fetched by the main process for the renderer.

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');

const { changesOrigin, createChangesHandler } = require('../src/changes-snapshot');
const { APP_ORIGIN, isChangesRequest, registerAppProtocol, resolveRequestPath } = require('../src/app-protocol');
const { resolveRendererConfig } = require('../src/runtime-config');

const RELEASE = JSON.parse(fs.readFileSync(path.join(__dirname, '..', 'release.config.json'), 'utf8'));
const SNAPSHOT_URL = `${APP_ORIGIN}/_forge/changes.json`;
const ORIGIN = 'https://app.example';
const BODY = JSON.stringify({ schema: 'forge.changes/v1', revision: 1, changes: {} });

const quiet = { info: () => {}, warn: () => {}, error: () => {} };

/** The endpoints the renderer is served when the release's main process runs with `env` over it. */
function served(release, env = {}) {
  const main = { ...RELEASE.main, ...env };
  return resolveRendererConfig({
    release,
    status: {
      rendererApiUrl: main.RELIANT_API_URL,
      gatewayUrl: main.RELIANT_GATEWAY_URL,
      controlPlaneUrl: main.RELIANT_CONTROL_PLANE_URL,
    },
    env: {},
  });
}

function json(body = BODY, init = {}) {
  return new Response(body, { status: 200, headers: { 'content-type': 'application/json; charset=utf-8' }, ...init });
}

function handlerFor(fetch, options = {}) {
  return createChangesHandler({ origin: () => ORIGIN, fetch, log: quiet, ...options });
}

async function assertNoSnapshot(response) {
  assert.strictEqual(response.status, 404);
  assert.strictEqual(response.headers.get('content-type'), 'text/plain');
}

test("a release build asks the release's own web app", () => {
  assert.strictEqual(changesOrigin(RELEASE.renderer, served(RELEASE.renderer)), 'https://app.reliantlabs.io');
});

test('a build with no release, or re-targeted at another server, has no web origin', () => {
  // A build from source: no release document.
  assert.strictEqual(changesOrigin({}, served({})), '');
  for (const env of [
    { RELIANT_API_URL: 'http://localhost:8080' },
    { RELIANT_API_URL: 'https://reliant.self-hosted.example' },
    { RELIANT_CONTROL_PLANE_URL: 'http://localhost:8090' },
  ]) {
    assert.strictEqual(changesOrigin(RELEASE.renderer, served(RELEASE.renderer, env)), '', JSON.stringify(env));
  }
  const noAppUrl = { ...RELEASE.renderer, APP_URL: '' };
  assert.strictEqual(changesOrigin(noAppUrl, served(noAppUrl)), '');
  const plainHttp = { ...RELEASE.renderer, APP_URL: 'http://app.example' };
  assert.strictEqual(changesOrigin(plainHttp, served(plainHttp)), '');
});

test('with no web origin nothing is requested', async () => {
  let requests = 0;
  const handler = createChangesHandler({ origin: () => '', fetch: async () => (requests++, json()), log: quiet });

  await assertNoSnapshot(await handler());
  assert.strictEqual(requests, 0);
});

test('fetches the one fixed path with no cookies or credentials, and answers JSON', async () => {
  const calls = [];
  const handler = handlerFor(async (url, init) => (calls.push({ url, init }), json()));

  const response = await handler();

  assert.strictEqual(response.status, 200);
  assert.strictEqual(response.headers.get('content-type'), 'application/json');
  assert.strictEqual(await response.text(), BODY);
  assert.strictEqual(calls.length, 1);
  const [{ url, init }] = calls;
  assert.strictEqual(url, `${ORIGIN}/_forge/changes.json`);
  assert.strictEqual(init.method, 'GET');
  assert.strictEqual(init.credentials, 'omit');
  assert.strictEqual(init.redirect, 'error');
  assert.strictEqual(init.headers, undefined);
  assert.strictEqual(init.body, undefined);
});

test('offline, missing, not JSON, or too big: no snapshot, and no error', async () => {
  const cases = {
    offline: async () => {
      throw new Error('net::ERR_INTERNET_DISCONNECTED');
    },
    missing: async () => new Response('nope', { status: 404 }),
    'a server error': async () => json('{}', { status: 500 }),
    'an SPA fallback page': async () => new Response('<!doctype html>', { status: 200, headers: { 'content-type': 'text/html' } }),
    'too big': async () => json('x'.repeat(65)),
    'no body': async () => new Response(null, { status: 204 }),
  };
  for (const [name, fetch] of Object.entries(cases)) {
    await assertNoSnapshot(await handlerFor(fetch, { maxBytes: 64 })()).catch((err) => {
      throw new Error(`${name}: ${err.message}`);
    });
  }
});

test('a slow origin is given up on, whether or not the fetch honours the abort', async () => {
  let signal;
  const never = handlerFor(
    (_url, init) => {
      signal = init.signal;
      return new Promise(() => {});
    },
    { timeoutMs: 20 }
  );
  await assertNoSnapshot(await never());
  assert.strictEqual(signal.aborted, true);

  // Headers arrive, the body never does.
  const stalls = handlerFor(async () => json(new ReadableStream({ start: () => {} })), { timeoutMs: 20 });
  await assertNoSnapshot(await stalls());
});

test('only the exact path on the app origin is the settings request', () => {
  assert.ok(isChangesRequest(SNAPSHOT_URL));
  assert.ok(isChangesRequest(`${SNAPSHOT_URL}?url=https://elsewhere.example`));
  for (const other of [
    `${APP_ORIGIN}/_forge/changes.json.map`,
    `${APP_ORIGIN}/_forge/other.json`,
    `${APP_ORIGIN}/_forge/changes.json/x`,
    'app://elsewhere/_forge/changes.json',
  ]) {
    assert.ok(!isChangesRequest(other), other);
  }
});

/** The scheme's handler as registered, over a web root that has only index.html. */
function registered(options) {
  let handle;
  registerAppProtocol({ handle: (_scheme, fn) => (handle = fn) }, path.resolve('/packaged/web'), quiet, {
    configScript: () => '',
    ...options,
  });
  return (url) => handle({ url, method: 'GET' });
}

test('the protocol answers with the handler, which is given nothing of the request', async () => {
  const seen = [];
  const request = registered({ changesHandler: async (...args) => (seen.push(args), json()) });

  const response = await request(`${SNAPSHOT_URL}?url=https://elsewhere.example`);

  assert.strictEqual(response.status, 200);
  assert.deepStrictEqual(seen, [[]]);
});

// A new web bundle in an older desktop app, whose protocol has no such handler:
// a 404, which the renderer's loadChanges reads as an empty store, silently.
test('without the handler the path is a missing file', async () => {
  assert.strictEqual(resolveRequestPath(SNAPSHOT_URL, path.resolve('/packaged/web'), () => false), null);
  assert.strictEqual((await registered({})(SNAPSHOT_URL)).status, 404);
});
