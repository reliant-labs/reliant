// Copyright (c) 2025 Reliant Labs

/**
 * Deleting a hosted app from its page (AppDeletion.tsx), end to end through
 * the generated DeployService hooks: only the RPCs are fakes, at the
 * transport. The step-up reducer, the refusal classification and the dialogs
 * are the real ones, so a refusal here is recognised as a real control
 * plane's would be (FailedPrecondition carrying `step_up_required` in
 * `x-forge-error-reason`).
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { forgetAppGrants } from "@/hooks/forge-app-deletion-queries";
import { formatDeletionTime } from "@/services/forge/appDeletion";

vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "http://127.0.0.1:8090",
  hasControlPlane: true,
}));

const navigate = vi.fn();
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => navigate,
}));

let role: string | null = "owner";
vi.mock("@/hooks/useOrgs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/hooks/useOrgs")>();
  return {
    ...actual,
    useActiveOrg: () => ({
      orgs: [],
      active: role ? { id: "org_1", name: "Acme", slug: "acme", role, isOwner: role === "owner", isDefault: true } : null,
      activeOrgId: role ? "org_1" : null,
      defaultOrgId: "org_1",
      canSwitch: false,
      isLoading: false,
      error: null,
      select: () => {},
    }),
  };
});

import { AppDeletionBanner, DeleteAppSection } from "../AppDeletion";

const SCHEDULED_AT = "2026-11-28T10:00:00.000Z";
const PURGE_AFTER = "2026-12-05T10:00:00.000Z";

const getAppDeletion = vi.fn();
const beginAppStepUp = vi.fn();
const completeAppStepUp = vi.fn();
const scheduleAppDeletion = vi.fn();
const cancelAppDeletion = vi.fn();
const listEnvironments = vi.fn();

const ts = (iso: string) => timestampFromDate(new Date(iso));

function scheduled(over: Record<string, unknown> = {}) {
  return { deletion: { project: "shop", scheduledAt: ts(SCHEDULED_AT), purgeAfter: ts(PURGE_AFTER), ...over } };
}

function stepUpRequired(): ConnectError {
  return new ConnectError(
    "this environment is protected: confirm with a step-up code (BeginStepUp/CompleteStepUp) first",
    Code.FailedPrecondition,
    new Headers({ "x-forge-error-reason": "step_up_required" })
  );
}

const secretsHref = (env: string) => `/forge/p/shop/secrets?env=${env}`;

function renderUi(ui: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

/** The dialog's code step, up to an entered code. */
async function sendAndType(code = "ABCDE-12345") {
  await userEvent.click(await screen.findByTestId("app-step-up-send"));
  await screen.findByTestId("app-step-up-code");
  await userEvent.type(screen.getByTestId("app-step-up-code"), code);
}

beforeEach(() => {
  vi.clearAllMocks();
  role = "owner";
  forgetAppGrants();
  setTransport(
    mockTransport({
      "controlplane.v1.DeployService/GetAppDeletion": (req: unknown) => getAppDeletion(req),
      "controlplane.v1.DeployService/BeginAppStepUp": (req: unknown) => beginAppStepUp(req),
      "controlplane.v1.DeployService/CompleteAppStepUp": (req: unknown) => completeAppStepUp(req),
      "controlplane.v1.DeployService/ScheduleAppDeletion": (req: unknown) => scheduleAppDeletion(req),
      "controlplane.v1.DeployService/CancelAppDeletion": (req: unknown) => cancelAppDeletion(req),
      "controlplane.v1.DeployService/ListEnvironments": (req: unknown) => listEnvironments(req),
    })
  );
  getAppDeletion.mockResolvedValue({});
  beginAppStepUp.mockResolvedValue({ sentTo: "j***@acme.dev", expiresAt: ts(new Date(Date.now() + 10 * 60_000).toISOString()) });
  completeAppStepUp.mockResolvedValue({ validUntil: ts(new Date(Date.now() + 15 * 60_000).toISOString()) });
  scheduleAppDeletion.mockImplementation(async () => {
    getAppDeletion.mockResolvedValue(scheduled());
    return { ...scheduled(), stoppedDeploymentIds: ["d1"] };
  });
  cancelAppDeletion.mockImplementation(async () => {
    getAppDeletion.mockResolvedValue({});
    return {};
  });
  listEnvironments.mockResolvedValue({ environments: [] });
});

afterEach(() => setTransport(null));

describe("Delete app (danger zone)", () => {
  it("is offered only once the control plane answered with nothing scheduled", async () => {
    getAppDeletion.mockRejectedValue(new ConnectError("not configured", Code.Unimplemented));
    const { unmount } = renderUi(<DeleteAppSection project="shop" />);
    await waitFor(() => expect(getAppDeletion).toHaveBeenCalled());
    expect(screen.queryByTestId("delete-app-section")).toBeNull();
    unmount();

    getAppDeletion.mockResolvedValue(scheduled());
    const second = renderUi(<DeleteAppSection project="shop" />);
    await waitFor(() => expect(getAppDeletion).toHaveBeenCalledTimes(2));
    expect(screen.queryByTestId("delete-app-section")).toBeNull();
    second.unmount();

    getAppDeletion.mockResolvedValue({});
    renderUi(<DeleteAppSection project="shop" />);
    expect(await screen.findByTestId("delete-app-section")).toBeTruthy();
    expect(getAppDeletion.mock.calls.at(-1)?.[0]).toMatchObject({ project: "shop" });
  });

  it("is disabled for a known member, and says who may", async () => {
    role = "member";
    renderUi(<DeleteAppSection project="shop" />);
    const open = (await screen.findByTestId("delete-app-open")) as HTMLButtonElement;
    expect(open.disabled).toBe(true);
    expect(screen.getByTestId("delete-app-needs-admin").textContent).toContain("org owner or admin");
  });

  it("explains the outcome, asks for the name, sends a code, and schedules after it", async () => {
    renderUi(
      <>
        <AppDeletionBanner project="shop" />
        <DeleteAppSection project="shop" />
      </>
    );
    await userEvent.click(await screen.findByTestId("delete-app-open"));
    const dialog = await screen.findByTestId("delete-app-dialog");
    const now = within(dialog).getByTestId("delete-app-now").textContent ?? "";
    expect(now).toContain("stops");
    expect(now).toContain("Deploys, promotions and new environments for it are refused");
    // True for an app that never had a public page: it says what happens to one, never that there was one.
    expect(now).toContain("Any public status page of its environments becomes private");
    expect(now).not.toMatch(/your (public )?status page (is|was)/i);
    // The accounts head the list of what the purge takes, not what happens now.
    expect(within(dialog).getByTestId("delete-app-purged").querySelector("li")).toHaveTextContent(
      "If the app has sign-in, its users' accounts"
    );
    const purged = within(dialog).getByTestId("delete-app-purged").textContent ?? "";
    for (const part of ["After 7 days", "Every environment and its data", "retained", "Release history", "images", "Custom domains", "certificates", "Secrets", "frees the name"]) {
      expect(purged).toContain(part);
    }
    expect(within(dialog).getByTestId("delete-app-kept").textContent).toContain("Activity, audit and spend history");

    const proceed = screen.getByTestId("delete-app-proceed") as HTMLButtonElement;
    expect(proceed.textContent).toBe("Send code");
    expect(proceed.disabled).toBe(true);
    await userEvent.type(screen.getByTestId("delete-app-confirm-input"), "sho");
    expect(proceed.disabled).toBe(true);
    await userEvent.type(screen.getByTestId("delete-app-confirm-input"), "p");
    expect(proceed.disabled).toBe(false);
    await userEvent.click(proceed);

    // Nothing is sent until the person asks.
    expect(await screen.findByTestId("app-step-up-intro")).toBeTruthy();
    expect(beginAppStepUp).not.toHaveBeenCalled();
    await sendAndType();
    expect(beginAppStepUp.mock.calls[0][0]).toMatchObject({ project: "shop" });
    expect(screen.getByTestId("app-step-up-sent").textContent).toContain("Sent to j***@acme.dev");

    await userEvent.click(screen.getByTestId("app-step-up-confirm"));
    await waitFor(() => expect(scheduleAppDeletion).toHaveBeenCalledTimes(1));
    expect(completeAppStepUp.mock.calls[0][0]).toMatchObject({ project: "shop", code: "ABCDE-12345" });
    expect(scheduleAppDeletion.mock.calls[0][0]).toMatchObject({ project: "shop" });

    // The dialog closes, the danger zone gives way to the banner.
    await waitFor(() => expect(screen.queryByTestId("delete-app-dialog")).toBeNull());
    expect(await screen.findByTestId("app-deletion-banner")).toBeTruthy();
    await waitFor(() => expect(screen.queryByTestId("delete-app-section")).toBeNull());
  });

  it("says when a code was not accepted, and schedules nothing", async () => {
    completeAppStepUp.mockRejectedValue(new ConnectError("the step-up code is not valid; request a new one", Code.PermissionDenied));
    renderUi(<DeleteAppSection project="shop" />);
    await userEvent.click(await screen.findByTestId("delete-app-open"));
    await userEvent.type(screen.getByTestId("delete-app-confirm-input"), "shop");
    await userEvent.click(screen.getByTestId("delete-app-proceed"));
    await sendAndType("WRONGCODE1");
    await userEvent.click(screen.getByTestId("app-step-up-confirm"));
    expect((await screen.findByTestId("app-step-up-invalid")).textContent).toContain("4 attempts left");
    expect(scheduleAppDeletion).not.toHaveBeenCalled();
  });

  it("tells someone asking again too soon to use the code they have, or wait a minute", async () => {
    beginAppStepUp.mockRejectedValue(
      new ConnectError("a step-up code was sent a moment ago; wait a minute before asking for another", Code.ResourceExhausted)
    );
    renderUi(<DeleteAppSection project="shop" />);
    await userEvent.click(await screen.findByTestId("delete-app-open"));
    await userEvent.type(screen.getByTestId("delete-app-confirm-input"), "shop");
    await userEvent.click(screen.getByTestId("delete-app-proceed"));
    await userEvent.click(await screen.findByTestId("app-step-up-send"));
    const notice = await screen.findByTestId("app-step-up-rate-limited");
    expect(notice.textContent).toContain("wait a minute");
    expect(screen.getByTestId("app-step-up-code")).toBeTruthy();
  });

  it("is a dead end, in words, when this deployment cannot send codes", async () => {
    beginAppStepUp.mockRejectedValue(new ConnectError("a step-up code cannot be sent to this account right now", Code.Unavailable));
    renderUi(<DeleteAppSection project="shop" />);
    await userEvent.click(await screen.findByTestId("delete-app-open"));
    await userEvent.type(screen.getByTestId("delete-app-confirm-input"), "shop");
    await userEvent.click(screen.getByTestId("delete-app-proceed"));
    await userEvent.click(await screen.findByTestId("app-step-up-send"));
    expect((await screen.findByTestId("app-step-up-failed")).textContent).toContain("can't send confirmation codes");
    expect(scheduleAppDeletion).not.toHaveBeenCalled();
  });

  it("names each protected environment, links to its Secrets step-up, and retries on the same app code", async () => {
    scheduleAppDeletion.mockRejectedValueOnce(stepUpRequired());
    listEnvironments.mockResolvedValue({
      environments: [
        { id: "e1", name: "prod", project: "shop", protected: true },
        { id: "e2", name: "staging", project: "shop", protected: false },
        { id: "e3", name: "prod", project: "blog", protected: true },
      ],
    });
    renderUi(<DeleteAppSection project="shop" secretsHref={secretsHref} />);
    await userEvent.click(await screen.findByTestId("delete-app-open"));
    await userEvent.type(screen.getByTestId("delete-app-confirm-input"), "shop");
    await userEvent.click(screen.getByTestId("delete-app-proceed"));
    await sendAndType();
    await userEvent.click(screen.getByTestId("app-step-up-confirm"));

    const refusal = await screen.findByTestId("app-deletion-refusal");
    expect(refusal.getAttribute("data-kind")).toBe("environment-step-up");
    expect(refusal.textContent).toContain("Each needs its own confirmation code");
    const envs = await screen.findByTestId("app-deletion-protected-envs");
    expect(envs.textContent).toContain("prod");
    expect(envs.textContent).not.toContain("staging");
    expect(screen.getByTestId("app-deletion-protected-secrets-prod").getAttribute("href")).toBe(secretsHref("prod"));

    // The app's own grant still holds: Try again needs no second code.
    await userEvent.click(screen.getByTestId("app-deletion-retry"));
    await waitFor(() => expect(scheduleAppDeletion).toHaveBeenCalledTimes(2));
    expect(beginAppStepUp).toHaveBeenCalledTimes(1);
    expect(completeAppStepUp).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(screen.queryByTestId("delete-app-dialog")).toBeNull());
  });

  it("asks for a new code when the app's own grant ran out before the write", async () => {
    // A grant that has already ended: the step_up_required can only be the app's.
    completeAppStepUp.mockResolvedValue({ validUntil: ts(new Date(Date.now() - 1_000).toISOString()) });
    scheduleAppDeletion.mockRejectedValueOnce(stepUpRequired());
    renderUi(<DeleteAppSection project="shop" />);
    await userEvent.click(await screen.findByTestId("delete-app-open"));
    await userEvent.type(screen.getByTestId("delete-app-confirm-input"), "shop");
    await userEvent.click(screen.getByTestId("delete-app-proceed"));
    await sendAndType();
    await userEvent.click(screen.getByTestId("app-step-up-confirm"));
    const refusal = await screen.findByTestId("app-deletion-refusal");
    expect(refusal.getAttribute("data-kind")).toBe("app-step-up");
    await userEvent.click(screen.getByTestId("app-deletion-retry"));
    expect(await screen.findByTestId("app-step-up-intro")).toBeTruthy();
  });

  it("shows a refusal from the server in words, with the rule first", async () => {
    scheduleAppDeletion.mockRejectedValueOnce(new ConnectError("the caller is not an owner or admin", Code.PermissionDenied));
    renderUi(<DeleteAppSection project="shop" />);
    await userEvent.click(await screen.findByTestId("delete-app-open"));
    await userEvent.type(screen.getByTestId("delete-app-confirm-input"), "shop");
    await userEvent.click(screen.getByTestId("delete-app-proceed"));
    await sendAndType();
    await userEvent.click(screen.getByTestId("app-step-up-confirm"));
    const error = await screen.findByTestId("app-deletion-error");
    expect(error.textContent).toContain("needs an org owner or admin");
    expect(error.textContent).toContain("the caller is not an owner or admin");
    expect(screen.queryByTestId("app-deletion-retry")).toBeNull();
  });
});

describe("a scheduled deletion", () => {
  it("shows when it was scheduled and when the purge may begin", async () => {
    getAppDeletion.mockResolvedValue(scheduled());
    renderUi(<AppDeletionBanner project="shop" />);
    const banner = await screen.findByTestId("app-deletion-banner");
    expect(banner.textContent).toContain("scheduled for deletion");
    expect(screen.getByTestId("app-deletion-scheduled-at").textContent).toBe(formatDeletionTime(SCHEDULED_AT));
    expect(screen.getByTestId("app-deletion-purge-after").textContent).toBe(formatDeletionTime(PURGE_AFTER));
    expect(screen.queryByTestId("app-deletion-purge-started")).toBeNull();
    expect(banner.textContent).toContain("does not restart its environments");
  });

  it("once the purge has started, says so and offers no cancel", async () => {
    getAppDeletion.mockResolvedValue(scheduled({ purgeStartedAt: ts("2026-12-05T11:00:00.000Z") }));
    renderUi(<AppDeletionBanner project="shop" />);
    const banner = await screen.findByTestId("app-deletion-banner");
    expect(banner.textContent).toContain("is being purged");
    expect(banner.textContent).toContain("If it has sign-in, its users' accounts go too.");
    expect(screen.getByTestId("app-deletion-purge-started").textContent).toBe(formatDeletionTime("2026-12-05T11:00:00.000Z"));
    expect(screen.queryByTestId("app-deletion-cancel-open")).toBeNull();
  });

  it("cancels after a code, and says the environments stay stopped", async () => {
    getAppDeletion.mockResolvedValue(scheduled());
    renderUi(<AppDeletionBanner project="shop" />);
    await userEvent.click(await screen.findByTestId("app-deletion-cancel-open"));
    const outcome = await screen.findByTestId("cancel-app-deletion-outcome");
    expect(outcome.textContent).toContain("does not restart");
    // Cancelling never makes a page public again; and it doesn't claim one was public.
    expect(screen.getByTestId("cancel-app-deletion-status-page")).toHaveTextContent(
      "A status page the deletion made private stays private until someone makes it public again."
    );
    await userEvent.click(screen.getByTestId("cancel-app-deletion-proceed"));
    await sendAndType();
    await userEvent.click(screen.getByTestId("app-step-up-confirm"));
    await waitFor(() => expect(cancelAppDeletion).toHaveBeenCalledTimes(1));
    expect(cancelAppDeletion.mock.calls[0][0]).toMatchObject({ project: "shop" });
    expect(scheduleAppDeletion).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByTestId("app-deletion-banner")).toBeNull());
  });

  it("is disabled for a known member", async () => {
    role = "member";
    getAppDeletion.mockResolvedValue(scheduled());
    renderUi(<AppDeletionBanner project="shop" />);
    expect(((await screen.findByTestId("app-deletion-cancel-open")) as HTMLButtonElement).disabled).toBe(true);
  });
});
