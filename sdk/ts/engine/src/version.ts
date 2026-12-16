// The SDK's identity on the wire: every call carries
// `Reliant-Client: engine-ts/<ENGINE_SDK_VERSION>`.
//
// The server's client-version gate (internal/clientversion) knows no
// `engine-ts` kind yet, so it serves these calls and counts them as an
// unparseable client; it never refuses one. A floor for this SDK is a
// follow-up: a new kind there and in ClientVersionPolicy.

/**
 * This package's version, the `version` in its package.json
 * (engine.test.ts fails when the two differ, so a release that bumps one
 * bumps both).
 */
export const ENGINE_SDK_VERSION = "0.1.0";

/** The request header that names the client and its version. */
export const RELIANT_CLIENT_HEADER = "Reliant-Client";

/** The value of {@link RELIANT_CLIENT_HEADER} this SDK sends. */
export const ENGINE_SDK_CLIENT_ID = `engine-ts/${ENGINE_SDK_VERSION}`;
