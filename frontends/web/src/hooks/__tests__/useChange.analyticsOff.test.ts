/**
 * A person who turned analytics off is still given the version they were
 * targeted with, and nothing records that they were: no `flag_evaluated`, which
 * for an account-unit change would carry their org's id.
 *
 * The real telemetry start, privacy setting and web runtime run; only the SDK
 * underneath is stubbed, so whatever reaches it is what would be sent.
 */

import { act, renderHook, waitFor } from "@testing-library/react";
import { Rum } from "@hyperdx/otel-web";
import { create } from "@bufbuild/protobuf";
import { analyticsOptedOut, loadChanges, type ChangeEvalContext, type ChangesStore } from "@reliantlabs/forge-web-runtime";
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

import { GetPrivacySettingsResponseSchema } from "@/gen/reliant/v1/settings_pb";
import { privacySettingsKey } from "@/hooks/privacy-queries";
import { setChangesStoreForTests, startChanges } from "@/lib/changesStore";
import { queryClient } from "@/lib/query-client";
import { initTelemetry, setTelemetryUserId } from "@/lib/telemetry";
import { useActiveOrgStore } from "@/store/activeOrgStore";

import { useChange } from "../useChange";

const sent = vi.spyOn(Rum, "addAction").mockImplementation(() => {});
vi.spyOn(Rum, "init").mockImplementation(() => {});
vi.spyOn(Rum, "setGlobalAttributes").mockImplementation(() => {});
vi.spyOn(Rum, "recordException").mockImplementation(() => {});

const exposures = (flag: string) =>
  sent.mock.calls.filter(([name, props]) => name === "flag_evaluated" && (props as { flag?: string }).flag === flag);

function setAnalytics(analyticsEnabled: boolean) {
  queryClient.setQueryData(
    privacySettingsKey(),
    create(GetPrivacySettingsResponseSchema, { crashReportingEnabled: true, analyticsEnabled }),
  );
}

/** `next` for everyone in every org: an account-unit rollout at 100%. */
async function storeWith(key: string): Promise<ChangesStore> {
  const snapshot = {
    schema: "forge.changes/v1",
    revision: 1,
    changes: {
      [key]: {
        variants: { current: "current", next: "next" },
        default_variant: "current",
        delivery: { mode: "rollout", unit: "account", run: "r_test1", salt: "r_test1", percent_bp: 10000, rollout_variant: "next" },
      },
    },
  };
  return loadChanges({ fetch: async () => new Response(JSON.stringify(snapshot)) });
}

async function answerFor(key: string) {
  setChangesStoreForTests(await storeWith(key));
  const read = (store: ChangesStore, ctx: ChangeEvalContext) => String(store.evaluate(key, ctx).value);
  const { result, unmount } = renderHook(() => useChange(read, "fallback", true));
  await waitFor(() => expect(result.current).toBeDefined());
  unmount();
  return result.current;
}

beforeAll(async () => {
  setRuntimeConfig({ OTEL_ENDPOINT: "https://ingest.example.dev/k/rbk_x" });
  setAnalytics(false);
  expect(await initTelemetry()).toBe(true);
  setTelemetryUserId({ id: "u_1" });
  useActiveOrgStore.setState({ userId: "u_1", chosenId: "org_a", effectiveId: "org_a", resolved: true, failure: null });
});

describe("a change seen with analytics off", () => {
  it("gives the targeted version and records nothing", async () => {
    setAnalytics(false);

    expect(await answerFor("analytics-off")).toBe("next");

    expect(exposures("analytics-off")).toEqual([]);
  });

  it("records it for someone with analytics on, who gets the same version", async () => {
    setAnalytics(true);

    expect(await answerFor("analytics-on")).toBe("next");

    expect(exposures("analytics-on")).toHaveLength(1);
  });

  // After a sign-out the runtime takes nothing until the next account's setting
  // loads (lib/analyticsGate.ts), and the org list can answer first. Nor would
  // a kept answer ever be recorded again.
  it("waits for the next account's setting after a sign-out, so its exposure is not lost", async () => {
    queryClient.removeQueries({ queryKey: privacySettingsKey() });
    setTelemetryUserId(null);
    await waitFor(() => expect(analyticsOptedOut()).toBe(true));
    setTelemetryUserId({ id: "u_1" });
    setChangesStoreForTests(await storeWith("next-account"));
    const read = (store: ChangesStore, ctx: ChangeEvalContext) => String(store.evaluate("next-account", ctx).value);
    const { result } = renderHook(() => useChange(read, "fallback", true));
    await act(() => startChanges());
    expect(result.current).toBeUndefined();

    act(() => setAnalytics(true));

    await waitFor(() => expect(result.current).toBe("next"));
    expect(exposures("next-account")).toHaveLength(1);
  });
});
