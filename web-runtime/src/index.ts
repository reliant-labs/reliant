// @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// Public barrel. Import batteries from "@reliantlabs/forge-web-runtime".
//
// Everything here is MECHANISM: the transport interceptor stack, the session,
// the error boundary, the toast queue, the <Resource> tristate ladder, W3C
// trace propagation, client RUM. Nothing here reaches into an application —
// app-shaped values (auth state, event subscriptions, toast markup) arrive as
// props, so an app can restyle or replace its own files freely.
//
// Presentation that a project is meant to own — the component library under
// src/components/ui, globals.css, nav, layout — deliberately stays in the
// scaffold and is NOT part of this package.

// The per-group docs below are JSDoc, not `//`, on purpose: TypeScript's
// declaration emit preserves JSDoc and DROPS line comments, and dist/ is now
// the whole of what this package publishes. `forge project libraries` reads
// this inventory out of the published barrel, and a consumer's editor shows
// it on hover — both would get symbols with no explanation otherwise.

/** Transport interceptor stack. */
export {
  authInterceptor,
  buildRuntimeInterceptors,
  errorNormalizeInterceptor,
  forService,
  headerInterceptor,
  interactionContextInterceptor,
  retryInterceptor,
  rpcSpanInterceptor,
  traceInterceptor,
  type RpcSpanOptions,
  type RuntimeInterceptorConfig,
  type ServiceRef,
} from "./interceptors.js";

/**
 * Version skew: the release handshake with the backend (x-forge-release),
 * update announcements (`onUpdateAvailable`, the `forge:update-available`
 * event), the client_outdated reload and chunk-load recovery. On by default
 * through buildRuntimeInterceptors, configured by the frontend's `skew`
 * declaration in KCL; RuntimeShell shows the update as a toast.
 */
export {
  CLIENT_OUTDATED_REASON,
  installChunkRecovery,
  isChunkLoadError,
  onUpdateAvailable,
  RELEASE_CONFIG_KEYS,
  RELEASE_HEADER,
  RELEASE_SEQ_HEADER,
  releaseInterceptor,
  resolveReleaseHandshake,
  UPDATE_AVAILABLE_EVENT,
  type ReleaseHandshakeConfig,
  type SkewReload,
  type UpdateAvailable,
} from "./release.js";

/**
 * Typed client errors, and the backend-framing strippers every surface that
 * SHOWS an error goes through.
 */
export {
  codeName,
  ConnectClientError,
  FORGE_ERROR_REASON_HEADER,
  isRetryableCode,
  normalizeError,
  stripServerFraming,
  userMessage,
} from "./errors.js";

/**
 * Mount-prefix helpers, for the URLs Next.js's router never sees — absolute
 * URLs handed to external systems that round-trip back into the app.
 *
 * Barrel-exported rather than behind a subpath: three string functions with
 * no imports, so there is no dependency footprint for a subpath to fence off.
 */
export {
  createBasePath,
  joinBasePath,
  normalizeBasePath,
  type BasePathHelpers,
} from "./basepath.js";

/**
 * Money and basis points as integers: format minor units through Intl, and
 * parse form input back to minor units without rounding.
 *
 * The web counterpart of forge/pkg/money — an int64 count of the currency's
 * minor unit plus an ISO 4217 code, exact past 2^53. Barrel-exported for the
 * same reason as the base-path helpers: it imports nothing.
 */
export {
  basisPointsToInput,
  currencyMinorDigits,
  formatBasisPoints,
  formatMinorUnits,
  minorUnitsToInput,
  parseBasisPoints,
  parseMinorUnits,
  type BasisPointsOptions,
  type MoneyOptions,
  type ParseBasisPointsOptions,
  type ParseMoneyOptions,
} from "./money.js";

/** W3C trace-context propagation. */
export {
  freshTraceparent,
  injectTraceContext,
  setTraceSampled,
  traceIdFrom,
  TRACEPARENT_RE,
  TRACERESPONSE_HEADER,
} from "./trace.js";

/**
 * Interactions: one root span for an operation the user perceives — click to
 * usable — that the RPCs made while it is open join as children. Framework-
 * free; `useInteractionEnd` is the React end. Safe with telemetry off (the
 * RPCs still share one trace id) and never throws.
 */
export {
  currentInteraction,
  DEFAULT_INTERACTION_SCOPE,
  DEFAULT_INTERACTION_TIMEOUT_MS,
  interaction,
  type Interaction,
  type InteractionAttributes,
  type InteractionEndAttributes,
  type InteractionOptions,
} from "./interaction.js";

/** The React end of an interaction: endAfterPaint() on the first ready commit. */
export { useInteractionEnd } from "./interaction-hooks.js";

/**
 * Session: the signed-in user, derived from the app's auth state and JWT
 * claims. Also published as the "./session" subpath, which imports only react.
 */
export {
  decodeJwt,
  fixedSession,
  SessionProvider,
  useSession,
  useSignedIn,
  type FixedSessionOptions,
  type JwtClaims,
  type Session,
  type SessionAuth,
  type SessionUser,
} from "./session.js";

/** The app-shell provider set: session + error boundary + toast host in one. */
export {
  RuntimeShell,
  updateAvailableToast,
  type RuntimeShellProps,
} from "./providers.js";

/** Error boundary with a designed crash fallback, for a route or a subtree. */
export {
  DefaultErrorFallback,
  RuntimeErrorBoundary,
} from "./error-boundary.js";

/** The toast queue. The app supplies the event source and the markup. */
export {
  RuntimeToastHost,
  type RuntimeToast,
  type RuntimeToastHostProps,
  type RuntimeToastAction,
  type RuntimeToastPayload,
  type RuntimeToastSink,
  type RuntimeToastVariant,
} from "./toast-host.js";

/** Route guarding: render a page only to a signed-in caller. */
export { RouteGuard, type RouteGuardProps } from "./route-guard.js";

/** Generic data-table container: the tristate ladder, filter and cursor pagination. */
export {
  Resource,
  type ResourceColumn,
  type ResourceSort,
  type ResourceProps,
  type ResourceStatus,
} from "./resource.js";

/**
 * Record a caught error with the browser telemetry SDK, when one is running.
 * A no-op otherwise, so it is safe in any catch block. The SDK itself arrives
 * through the "/telemetry" subpath, never the barrel.
 */
export {
  reportException,
  setExceptionReporter,
  type ExceptionAttributes,
} from "./error-reporter.js";

/**
 * Where failed RPCs are reported: installDevLogging installs a sink that
 * writes each as an `rpc failed procedure=… code=… trace_id=…` error line to
 * the dev log; an app may install its own.
 */
export {
  formatRpcFailure,
  setRpcFailureSink,
  type RpcFailure,
  type RpcFailureSink,
} from "./rpc-failure-log.js";

/** The server trace id a failed RPC's error carries (ConnectClientError.traceId). */
export { SERVER_TRACE_ID_ATTRIBUTE, serverTraceIdOf } from "./trace-id.js";

/**
 * Product events, the signed-in user and the consent kill-switch for browser
 * telemetry. Like reportException these are safe to call anywhere — no-ops on
 * the server and when telemetry is off — and calls made while the SDK is still
 * loading are held and replayed. The SDK itself arrives through the
 * "/telemetry" subpath, never the barrel.
 */
export {
  disableTelemetry,
  KIND_PROP,
  KIND_STATE,
  setTelemetryOrg,
  setTelemetryUser,
  track,
  type TrackOptions,
  type TrackProps,
  type TrackValue,
} from "./track.js";

/**
 * The analytics tiers (off / aggregate / identified / full): cookieless
 * `aggregate` by default, which stores nothing on the device. An app in
 * `analytics: "full"` calls grantAnalyticsConsent() once its consent manager
 * says yes (the persistent visitor id, the session cookie, multi-day
 * attribution and replay follow) and revokeAnalyticsConsent() when it is
 * withdrawn; optOutOfAnalytics() is a person's objection to analytics at all.
 * GPC / DNT cap a browser at aggregate with no user id.
 */
export {
  ANALYTICS_OPT_OUT_STORAGE_KEY,
  RESERVED_EVENT_PREFIXES,
  analyticsOptedOut,
  analyticsTier,
  grantAnalyticsConsent,
  optOutOfAnalytics,
  revokeAnalyticsConsent,
  type AnalyticsMode,
  type AnalyticsTier,
} from "./track.js";

/**
 * Feature-flag exposures: `trackExposure(flag, variant)` records one
 * `flag_evaluated` per person, flag and variant per day, and
 * `forgeExposureHook` does it for every OpenFeature evaluation
 * (`OpenFeature.addHooks(forgeExposureHook)`).
 */
export {
  FLAG_EVALUATED_EVENT,
  forgeExposureHook,
  trackExposure,
  type ExposureEvaluationDetails,
  type ExposureHookContext,
  type ExposureOptions,
} from "./exposure.js";

/**
 * Forge Changes evaluated in the browser: remote config, gradual rollouts and
 * A/B tests as one model, decided locally from a versioned snapshot with
 * sticky, hash-based cohorts. The twin of forge/pkg/changes (same results,
 * one shared set of golden vectors); renamed here because the barrel is flat
 * (`evaluateChange` is changes.ts's `evaluate`). Imports nothing.
 */
export {
  evaluate as evaluateChange,
  parseSnapshot as parseChangesSnapshot,
  previewHash as changePreviewHash,
  type EvalContext as ChangeEvalContext,
  type Reason as ChangeReason,
  type Result as ChangeResult,
  type Snapshot as ChangesSnapshot,
} from "./changes.js";

/**
 * Forge Changes for an app: `loadChanges()` fetches the environment's
 * snapshot (`/_forge/changes.json`) once per page and never rejects;
 * `store.evaluate(key, ctx)` decides a change and records `flag_evaluated`
 * (provider forge, with run, unit, reason and revision) for enrolled,
 * preview and everyone results. `changeBool` / `changeString` /
 * `changeNumber` / `changeJson` read a result with the default in code.
 */
export {
  CHANGES_SNAPSHOT_URL,
  changeBool,
  changeJson,
  changeNumber,
  changeString,
  loadChanges,
  type ChangesStore,
  type LoadChangesOptions,
} from "./changes-store.js";

/**
 * The OpenFeature web provider for Forge Changes, typed structurally (no
 * OpenFeature dependency):
 * `OpenFeature.setProvider(forgeChangesProvider(await loadChanges()))`.
 */
export {
  forgeChangesProvider,
  type ChangesProvider,
  type ChangesProviderContext,
  type ChangesResolution,
} from "./changes-provider.js";

/**
 * The standard auth events (`auth_signed_up`, `auth_signed_in`,
 * `auth_signed_out`) the console counts users from. `identifyUser(id)` is what
 * an app calls wherever it learns who is signed in: it attaches the id to
 * telemetry and sends one `resumed` sign-in per user per day.
 * `trackAuthEvent` is for an app whose auth never touches a forge server
 * (forge's managed auth reports these from the server). Same guarantees as
 * track(), and nothing is sent under GPC or DNT.
 */
export {
  AUTH_SEEN_STORAGE_KEY,
  identifyUser,
  trackAuthEvent,
  type AuthEventKind,
  type AuthEventProps,
  type AuthMethod,
  type IdentifyUserOptions,
} from "./auth-events.js";

/**
 * The route a page view is recorded as: `normalizeRoute(pathname, basePath)`
 * cuts the query and fragment, strips the basePath and replaces id-looking
 * segments with `:id` — the same naming the runtime's automatic
 * `page_viewed` events use, for an app that names routes on its own events.
 */
export {
  MAX_ROUTE_CHARS,
  PAGE_VIEWED_EVENT,
  ROUTE_ID_PLACEHOLDER,
  normalizeRoute,
} from "./page-views.js";

/**
 * Engaged time: each page view ends in one `page_engaged {route, view_id,
 * engaged_ms, scroll_pct}` — visible, focused, active time (a 30 s idle cutoff, capped
 * at 30 minutes) and how far down the document the reader got.
 */
export {
  ENGAGEMENT_IDLE_MS,
  MAX_ENGAGED_MS,
  PAGE_ENGAGED_EVENT,
} from "./page-engagement.js";

/**
 * Visitor identity and campaign attribution: `withAttribution(url)` appends
 * this browser's `rid` and captured `utm_*` to an outbound link (a marketing
 * site pointing at the app); the runtime reads them on arrival and emits one
 * `user_identified` event at first sign-in. Consent-gated like track().
 * `getAttribution()` is the captured record (to stamp on a site's own events);
 * `visitorId()` is the anonymous id product events carry as `visitor.id`
 * (only in the `full` tier; "" below it), which a Forge Changes `visitor` unit
 * evaluates on; the storage keys are exported so a site that withdraws consent
 * can erase them.
 *
 * Ad click ids are their own consent purpose: grantAdsConsent() (on every
 * page load, once the consent manager says yes to ad measurement) keeps the
 * visit's `gclid` / `gbraid` / `wbraid` and Meta's `fbc` (from `fbclid`) while
 * attribution runs, never under GPC / DNT; getAdClicks() reads them for the
 * app's own signup handoff, and withAttribution passes them, with `ads=1`,
 * only to a first-party link. They are never put on an event.
 */
export {
  AD_CLICKS_STORAGE_KEY,
  AD_CLICK_PARAMS,
  ADS_CONSENT_PARAM,
  adsConsentGranted,
  fbcFromFbclid,
  getAdClicks,
  grantAdsConsent,
  parseAdClicks,
  revokeAdsConsent,
  type AdClicks,
  ATTRIBUTION_STORAGE_KEY,
  IDENTIFIED_USER_STORAGE_KEY,
  UTM_PARAMS,
  VISITOR_ID_STORAGE_KEY,
  getAttribution,
  visitorId,
  withAttribution,
  type AppClient,
  type Attribution,
  type AttributionTouch,
  type WithAttributionOptions,
} from "./attribution.js";

/**
 * Dev-only browser log forwarding: mirrors console output and uncaught errors
 * to the dev server, which prints them into
 * `.forge/logs/<env>/frontend_<name>.log`. No-ops unless `dev: true`, and the
 * receiving endpoint exists only in a dev server — so a production bundle
 * neither posts nor has anywhere to post to.
 */
export {
  DEV_LOG_ENDPOINT,
  devLoggingInstalled,
  installDevLogging,
  uninstallDevLogging,
  type DevLoggingOptions,
  type DevLogPayload,
} from "./devlog.js";
