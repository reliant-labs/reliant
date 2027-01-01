// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// plugins/with-forge-links.js — an Expo config plugin that associates the app
// with the https host of its universal link (iOS) and App Link (Android), so
// the sign-in callback can be `https://<host>/<path>` instead of a private-use
// scheme another app on the device could claim.
//
// It reads two values from the environment of the `expo prebuild` / `expo run`
// that runs it. `forge env up` sets them in its launch env and ALSO writes them
// to .forge-app-links.json beside this app (prebuild is a command you run, not
// a child of forge), which is the fallback; an environment variable wins.
//
//   FORGE_UNIVERSAL_LINK   the app's forge.ClientApp.universal_link: an exact
//                          https URL such as
//                          https://links.acme.dev/auth/handoff/callback
//   FORGE_APP_LINK_MODE    "developer" appends ?mode=developer to the iOS
//                          entitlements, so the device fetches the
//                          association file from the host directly instead
//                          of from Apple's CDN (which can lag by hours).
//                          Honoured only by a dev-signed build; forge sets
//                          it for a local env and never for a deployed one.
//
// With no link it does NOTHING: a project that declares none ships no claim
// it cannot verify. What it adds:
//
//   ios.associatedDomains   applinks:<host> and webcredentials:<host>
//   android.intentFilters   a VIEW filter, autoVerify, https <host>, with the
//                           link's exact path (the callback, and nothing else
//                           on the host)
//
// The files that bind the app to that host are rendered by forge at deploy
// (/.well-known/apple-app-site-association and assetlinks.json).

const fs = require("node:fs");
const path = require("node:path");

const CONFIG_FILE = ".forge-app-links.json";
const HOST_RE = /^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;

function readFileConfig(root) {
  try {
    return JSON.parse(fs.readFileSync(path.join(root, CONFIG_FILE), "utf8"));
  } catch {
    return {};
  }
}

/** The host and exact path of an https universal link; throws on anything an association file cannot serve. */
function parseLink(raw) {
  let url;
  try {
    url = new URL(raw);
  } catch {
    url = null;
  }
  if (
    !url ||
    url.protocol !== "https:" ||
    url.search ||
    url.hash ||
    url.username ||
    url.password ||
    /[*#?]/.test(raw)
  ) {
    throw new Error(
      `with-forge-links: FORGE_UNIVERSAL_LINK ${JSON.stringify(raw)} must be an exact https URL (no query, fragment, wildcard or user info)`,
    );
  }
  if (url.port || !HOST_RE.test(url.hostname)) {
    throw new Error(
      `with-forge-links: FORGE_UNIVERSAL_LINK ${JSON.stringify(raw)} must be a bare lowercase hostname (no port, wildcard or IP address)`,
    );
  }
  if (url.pathname === "/" || url.pathname === "") {
    throw new Error(
      `with-forge-links: FORGE_UNIVERSAL_LINK ${JSON.stringify(raw)} names no path: the app claims one callback path, not its whole host`,
    );
  }
  return { host: url.hostname, path: url.pathname };
}

/**
 * The plugin's settings: environment first, then the file forge writes. The
 * two are never mixed: a link from the environment (a store build) must not
 * pick up the developer mode a local `forge env up` left in the file.
 */
function resolveSettings(env = process.env, root = process.cwd()) {
  const file = env.FORGE_UNIVERSAL_LINK === undefined ? readFileConfig(root) : {};
  const raw = (env.FORGE_UNIVERSAL_LINK ?? file.FORGE_UNIVERSAL_LINK ?? "").trim();
  const mode = env.FORGE_APP_LINK_MODE ?? file.FORGE_APP_LINK_MODE ?? "";
  return { link: raw ? parseLink(raw) : null, developer: mode === "developer" };
}

function associatedDomains(host, developer) {
  const suffix = developer ? "?mode=developer" : "";
  return [`applinks:${host}${suffix}`, `webcredentials:${host}${suffix}`];
}

function intentFilter(link) {
  return {
    action: "VIEW",
    autoVerify: true,
    data: [{ scheme: "https", host: link.host, path: link.path }],
    category: ["BROWSABLE", "DEFAULT"],
  };
}

function sameFilter(a, b) {
  return JSON.stringify(a) === JSON.stringify(b);
}

/**
 * Pure: the Expo config with the association applied. Idempotent, and it keeps
 * every entitlement and intent filter the app already declares.
 */
function applyAppLinks(config, settings) {
  if (!settings.link) return config;
  const { link } = settings;
  const ios = config.ios ?? {};
  const have = ios.associatedDomains ?? [];
  const want = associatedDomains(link.host, settings.developer);
  // A previous run's entry for the same host in the other mode is replaced, not
  // duplicated: developer mode must not stick once the env no longer sets it.
  const hostOf = (entry) => entry.replace(/\?mode=developer$/, "");
  const wantedHosts = new Set(want.map(hostOf));
  const kept = have.filter((entry) => !wantedHosts.has(hostOf(entry)));

  const android = config.android ?? {};
  const filter = intentFilter(link);
  // Do not remove an app-owned filter merely because it shares our host:
  // it may route unrelated paths. The plugin's addition is idempotent by its
  // complete structure, not by the authority alone.
  const filters = [...(android.intentFilters ?? [])];
  if (!filters.some((existing) => sameFilter(existing, filter))) filters.push(filter);

  return {
    ...config,
    ios: { ...ios, associatedDomains: [...kept, ...want] },
    android: { ...android, intentFilters: filters },
  };
}

/** The Expo config plugin entry point: `plugins: ["./plugins/with-forge-links"]`. */
function withForgeLinks(config) {
  return applyAppLinks(config, resolveSettings());
}

module.exports = withForgeLinks;
module.exports.applyAppLinks = applyAppLinks;
module.exports.resolveSettings = resolveSettings;
module.exports.parseLink = parseLink;
module.exports.CONFIG_FILE = CONFIG_FILE;
