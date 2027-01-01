/**
 * The desktop app, with analytics off: the settings it loads from its own
 * origin still give the targeted version, and no `flag_evaluated` is sent.
 *
 * The real snapshot load, telemetry start, privacy setting and web runtime run;
 * only the network and the SDK underneath are stubbed.
 */

import { renderHook, waitFor } from "@testing-library/react";
import { Rum } from "@hyperdx/otel-web";
import { create } from "@bufbuild/protobuf";
import type { ChangeEvalContext, ChangesStore } from "@reliantlabs/forge-web-runtime";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { setRuntimeConfig } from "@/test/runtimeConfig";

vi.mock("@/lib/constants", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/constants")>()),
  isDev: false,
}));
vi.mock("@/lib/auth/use-auth", () => ({
  useAuthIdentity: () => ({ id: "u_1", isAnonymous: false, isApiKey: false }),
}));
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));
vi.mock("@/lib/appFirstLaunch", () => ({ reportFirstLaunch: async () => {} }));

import { GetPrivacySettingsResponseSchema } from "@/gen/reliant/v1/settings_pb";
import { privacySettingsKey } from "@/hooks/privacy-queries";
import { queryClient } from "@/lib/query-client";
import { initTelemetry, setTelemetryUserId } from "@/lib/telemetry";
import { useActiveOrgStore } from "@/store/activeOrgStore";

import { useChange } from "../useChange";

const sent = vi.spyOn(Rum, "addAction").mockImplementation(() => {});
vi.spyOn(Rum, "init").mockImplementation(() => {});
vi.spyOn(Rum, "setGlobalAttributes").mockImplementation(() => {});
vi.spyOn(Rum, "recordException").mockImplementation(() => {});

const snapshot = {
  schema: "forge.changes/v1",
  revision: 1,
  changes: {
    workspace: {
      variants: { current: "current", next: "next" },
      default_variant: "current",
      delivery: { mode: "rollout", unit: "account", run: "r_test1", salt: "r_test1", percent_bp: 10000, rollout_variant: "next" },
    },
  },
};
const fetched = vi.fn(async (url: string) =>
  url === "/_forge/changes.json" ? new Response(JSON.stringify(snapshot)) : new Response("", { status: 404 }),
);

beforeAll(async () => {
  window.electronAPI = {} as NonNullable<Window["electronAPI"]>;
  vi.stubGlobal("fetch", fetched);
  setRuntimeConfig({ OTEL_ENDPOINT: "https://ingest.example.dev/k/rbk_x" });
  queryClient.setQueryData(
    privacySettingsKey(),
    create(GetPrivacySettingsResponseSchema, { crashReportingEnabled: true, analyticsEnabled: false }),
  );
  expect(await initTelemetry()).toBe(true);
  setTelemetryUserId({ id: "u_1" });
  useActiveOrgStore.setState({ userId: "u_1", chosenId: "org_a", effectiveId: "org_a", resolved: true, failure: null });
});

describe("a change seen in the desktop app with analytics off", () => {
  it("gives the targeted version and records nothing", async () => {
    const read = (store: ChangesStore, ctx: ChangeEvalContext) => String(store.evaluate("workspace", ctx).value);
    const { result } = renderHook(() => useChange(read, "fallback", true));

    await waitFor(() => expect(result.current).toBe("next"));

    expect(fetched).toHaveBeenCalledWith("/_forge/changes.json", expect.anything());
    expect(sent.mock.calls.filter(([name]) => name === "flag_evaluated")).toEqual([]);
  });
});
