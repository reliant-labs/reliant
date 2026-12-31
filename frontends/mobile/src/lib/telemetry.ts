// yours: scaffolded once, never overwritten. Telemetry is off until configured.
// EXPO_PUBLIC_FORGE_OTEL_LOGS_URL is the complete logs URL from `forge obs
// client-key` or your own relay, including /v1/logs. Public variables are
// bundled into the app: never put an ingest token or other secret in them.
// EXPO_PUBLIC_FORGE_CLIENT_APP_NAME must match the forge.ClientApp name; it
// defaults to this frontend's scaffold name. EXPO_PUBLIC_ENVIRONMENT labels
// the deployment. Exception messages and stacks are not sent by default.
import * as Application from "expo-application";
import { fetch as expoFetch } from "expo/fetch";
import { AppState } from "react-native";
import { createNativeTelemetry } from "@reliantlabs/forge-web-runtime/native-telemetry";

type Handler = (error: unknown, isFatal?: boolean) => void;
type ErrorUtilsLike = {
  getGlobalHandler?: () => Handler;
  setGlobalHandler?: (handler: Handler) => void;
};
type TelemetryGlobal = typeof globalThis & {
  ErrorUtils?: ErrorUtilsLike;
  __forgeNativeTelemetryInitialized?: boolean;
};

/** Start one session per launch. Empty or "off" disables all collection. */
export function initNativeTelemetry(
  config = {
    // forge:lint-disable-next-line forgeconv-frontend-process-env: The optional publishable logs URL is intentionally bound to the native build.
    endpoint: process.env.EXPO_PUBLIC_FORGE_OTEL_LOGS_URL,
    // forge:lint-disable-next-line forgeconv-frontend-process-env: The app identity matches this binary's declared ClientApp.
    serviceName: process.env.EXPO_PUBLIC_FORGE_CLIENT_APP_NAME,
    // forge:lint-disable-next-line forgeconv-frontend-process-env: The stage labels the installed build, not a post-deploy web config.
    environment: process.env.EXPO_PUBLIC_ENVIRONMENT || process.env.NODE_ENV,
  },
): void {
  const endpoint = (config.endpoint ?? "").trim();
  // forge:lint-disable-next-line forgeconv-frontend-process-env: Test-runner guard; do not send telemetry from a Jest run.
  if (process.env.JEST_WORKER_ID || !endpoint || endpoint.toLowerCase() === "off") return;
  const root = globalThis as TelemetryGlobal;
  if (root.__forgeNativeTelemetryInitialized) return;
  root.__forgeNativeTelemetryInitialized = true;

  const client = createNativeTelemetry({
    endpoint,
    serviceName: config.serviceName?.trim() || "mobile",
    version: Application.nativeApplicationVersion || "unknown",
    build: Application.nativeBuildVersion || "unknown",
    environment: config.environment,
    transport: expoFetch,
  });
  const errors = root.ErrorUtils;
  if (errors?.getGlobalHandler && errors.setGlobalHandler) {
    const previous = errors.getGlobalHandler();
    errors.setGlobalHandler((error, isFatal) => {
      try {
        if (isFatal) client.reportFatal(error);
        else client.reportError(error);
      } finally {
        previous(error, isFatal);
      }
    });
  }
  AppState.addEventListener("change", (state) => {
    if (state === "background") void client.flush();
  });
  void client.flush();
}
