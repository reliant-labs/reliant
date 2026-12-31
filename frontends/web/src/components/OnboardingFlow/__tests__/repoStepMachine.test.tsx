/**
 * The repo step when the account has no machine yet.
 *
 * Checkout was the only step before it that committed, so a person who owed
 * nothing (a subscriber, or a coupon redeemed on the machine step) reached it
 * with no machine. The clone had nowhere to go, and the commit that would have
 * made one ran after the clone: "Your machine is still starting", for ever.
 *
 * The route, the steps, the commit and the clone are all real. Only the server
 * is faked, and it has no machine until CreateDaemon is called.
 */
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));
vi.mock("@/hooks/useAuthMode", () => ({ useAuthMode: () => ({ authMode: "supabase", loading: false }) }));

import { BillingService } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { DaemonService } from "@/gen/controlplane/services/daemon/v1/daemon_pb";
import { GitCredentialService } from "@/gen/controlplane/services/git_credential/v1/git_credential_pb";
import { UserService } from "@/gen/controlplane/services/user/v1/user_pb";
import { DaemonInfoSchema, DaemonRegistryService, DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { ProjectSchema, ProjectService } from "@/gen/reliant/v1/project_pb";
import { SettingsService } from "@/gen/reliant/v1/settings_pb";
import { setTransport } from "@/lib/connect";
import { EventBusProvider } from "@/lib/event-context";
import { resetGoneMachinesForTest } from "@/lib/goneMachines";
import { queryClient } from "@/lib/query-client";
import { onboardingSearchSchema } from "@/routeSchemas";
import { resetUserCache } from "@/services/controlPlane/onboarding";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useAuthStore } from "@/store/authStore";

import { __resetCommitsForTest } from "../commitLaunchPlan";
import { OnboardingRoute } from "../OnboardingRoute";
import type { LaunchPlan } from "../types";

const XL = 10;
const UNSPECIFIED = 0;
const NO_MACHINE_COPY = /your machine is still starting/i;

type Machine = MessageInitShape<typeof DaemonInfoSchema>;

/** A machine made after the account, so the returning-user heal would count it. */
function machine(daemonId: string, name: string, status: DaemonStatus, lastStatusMessage = "") {
  return create(DaemonInfoSchema, { daemonId, name, status, lastStatusMessage, daemonType: "managed", createdAt: { seconds: 2000n } });
}

function fakeServer({ eligible = true, machines = [] as Machine[] } = {}) {
  const world = {
    eligible,
    machines: machines.map((m) => create(DaemonInfoSchema, m)),
    /** A machine CreateDaemon has made that the list has not heard of yet. */
    unlisted: null as ReturnType<typeof machine> | null,
    listIsLate: false,
    /** The next CreateDaemon, or clone, is refused with this. */
    createError: null as ConnectError | null,
    cloneError: null as ConnectError | null,
    calls: [] as string[],
    creates: [] as number[],
    completions: [] as unknown[],
    clonedOn: "",
    completed: false,
  };
  const transport = createRouterTransport(({ service }) => {
    service(UserService, {
      getCurrentUser: () => ({
        user: { id: "alice", email: "a@example.com", onboardingCompleted: world.completed, createdAt: { seconds: 1000n } },
      }),
      completeOnboarding: (req) => {
        world.calls.push("CompleteOnboarding");
        world.completions.push(req.onboardingData);
        world.completed = true;
        return {};
      },
    });
    service(BillingService, {
      getCurrentUserComputeEligibility: () => ({ eligible: world.eligible, allowedDaemonSizes: ["m", "xl"] }),
      getCurrentUserWalletOverview: () => ({ overview: { wallet: { balanceUsdNanos: 5_000_000_000n } } }),
      listPlans: () => ({
        plans: [
          { id: "plan_compute_m", productId: "prod_compute", priceCents: 4000n, structuredLimits: { allowedDaemonSizes: ["m"] } },
          { id: "plan_compute_xl", productId: "prod_compute", priceCents: 16000n, structuredLimits: { allowedDaemonSizes: ["m", "xl"] } },
        ],
      }),
      redeemCoupon: () => {
        world.eligible = true;
        return { kind: 2, computeMinutes: 600n };
      },
    });
    service(DaemonRegistryService, { listDaemons: () => ({ daemons: world.machines }) });
    service(DaemonService, {
      createDaemon: (req) => {
        world.calls.push("CreateDaemon");
        world.creates.push(req.size);
        const refusal = world.createError;
        world.createError = null;
        if (refusal) throw refusal;
        const existing = world.machines.find((m) => m.name === req.name);
        const made = machine(existing?.daemonId ?? "new", req.name, DaemonStatus.PENDING);
        if (world.listIsLate) world.unlisted = made;
        else world.machines = [...world.machines.filter((m) => m.name !== req.name), made];
        return { daemon: { id: made.daemonId } };
      },
      resumeDaemon: () => {
        world.calls.push("ResumeDaemon");
        return {};
      },
    });
    service(GitCredentialService, {
      getGitCredential: () => ({ hasToken: true, provider: "github" }),
      listGitRepos: () => ({ repos: [{ fullName: "alice/app", cloneUrl: "https://github.com/alice/app.git", defaultBranch: "main" }] }),
    });
    service(ProjectService, {
      listProjects: () => ({ projects: [] }),
      createProject: (req) => ({ project: create(ProjectSchema, { id: "p-1", name: req.name, path: req.path }) }),
      createProjectFromRepo: (req) => {
        // The server reads the same registry: an unlisted machine is unknown to it.
        if (!world.machines.some((m) => m.daemonId === req.daemonId)) throw new ConnectError("machine not found", Code.NotFound);
        const refusal = world.cloneError;
        world.cloneError = null;
        if (refusal) throw refusal;
        world.calls.push("CreateProjectFromRepo");
        world.clonedOn = req.daemonId;
        return { project: create(ProjectSchema, { id: "p-2", name: "app" }), queued: true };
      },
    });
    // An AI account, so the returning-user heal has everything it needs but a machine.
    service(SettingsService, {
      getProviderStatuses: () => ({ providers: [{ provider: "anthropic", configured: true, apiKeyConfigured: true }] }),
    });
  });
  return { world, transport };
}

function mount(transport: ReturnType<typeof fakeServer>["transport"], plan?: Partial<LaunchPlan>) {
  setTransport(transport);
  useAuthStore.setState({ user: { id: "alice", email: "a@example.com" } as never, session: { access_token: "t" } as never, initialized: true, loading: false });
  useActiveOrgStore.setState({ userId: "alice", chosenId: "org-a", effectiveId: "org-a", resolved: true, failure: null });
  const root = createRootRoute({ component: Outlet });
  const authed = createRoute({ getParentRoute: () => root, id: "_authenticated", component: Outlet });
  const onboarding = createRoute({ getParentRoute: () => authed, path: "/onboarding", validateSearch: onboardingSearchSchema, component: OnboardingRoute });
  const search = plan ? `?plan=${encodeURIComponent(JSON.stringify(plan))}` : "";
  const router = createRouter({
    routeTree: root.addChildren([authed.addChildren([onboarding])]),
    history: createMemoryHistory({ initialEntries: [`/onboarding${search}`] }),
  });
  render(
    <QueryClientProvider client={queryClient}>
      <EventBusProvider>
        <RouterProvider router={router} />
      </EventBusProvider>
    </QueryClientProvider>,
  );
}

const button = (name: RegExp) => screen.findByRole("button", { name });
const click = async (name: RegExp) => fireEvent.click(await button(name));
const cloneButton = () => button(/clone and continue/i);

async function redeemCoupon() {
  if (!screen.queryByPlaceholderText(/code/i)) await click(/coupon|code/i);
  fireEvent.change(await screen.findByPlaceholderText(/code/i), { target: { value: "FREE" } });
  await click(/redeem|apply/i);
}

/** The machine step (cloud, XL) and the model step (Reliant credit). */
async function chooseCloudAndModel({ redeemOnMachineStep = false } = {}) {
  fireEvent.click(await screen.findByTestId("compute-cloud-toggle"));
  if (redeemOnMachineStep) await redeemCoupon();
  fireEvent.click(await screen.findByRole("button", { name: /^XL/ }));
  await click(/^continue with XL/i);
  fireEvent.click(await button(/^reliant credit$/i));
  await click(/start with reliant/i);
}

/** "Connect GitHub" through to the confirm screen. Nothing is clicked there. */
async function pickRepo() {
  fireEvent.click(await screen.findByTestId("onboarding-choice-github"));
  await click(/alice\/app/);
  await cloneButton();
}

async function clone() {
  fireEvent.click(await cloneButton());
}

/** The step is done with the server once it shows the commit's progress screen. */
async function cloned(world: ReturnType<typeof fakeServer>["world"]) {
  await screen.findByTestId("task-provision_daemon");
  expect(world.calls).toContain("CreateProjectFromRepo");
  expect(world.calls).toContain("CompleteOnboarding");
}

/** Creates that name a size. The clone's repo refresh names none. */
const provisions = (world: ReturnType<typeof fakeServer>["world"]) => world.creates.filter((size) => size !== UNSPECIFIED);

afterEach(() => {
  vi.useRealTimers();
  // Unmount first: a mounted step would send its next request to the network.
  cleanup();
  setTransport(null);
  __resetCommitsForTest();
  resetGoneMachinesForTest();
  resetUserCache();
  sessionStorage.clear();
  localStorage.clear();
});

describe("repo step with no machine", () => {
  it.each([
    { who: "a subscriber", eligible: true, redeemOnMachineStep: false },
    { who: "a coupon redeemed on the machine step", eligible: false, redeemOnMachineStep: true },
  ])("$who: the click makes the picked machine once, then clones", async ({ eligible, redeemOnMachineStep }) => {
    const { world, transport } = fakeServer({ eligible });
    mount(transport);
    await chooseCloudAndModel({ redeemOnMachineStep });
    await pickRepo();
    // Nothing billable is made before the person asks for the clone.
    expect(world.creates).toEqual([]);

    await clone();

    await cloned(world);
    expect(provisions(world)).toEqual([XL]);
    expect(world.calls).toEqual(["CreateDaemon", "CreateDaemon", "CreateProjectFromRepo", "CompleteOnboarding"]);
    // Finished by the step, not by the returning-user heal seeing the new machine.
    expect(JSON.stringify(world.completions)).not.toContain("returning_user");
  });

  // The control for the assertion above: this server can set the heal off.
  it("completes on arrival for a returning user who already has a machine", async () => {
    const { world, transport } = fakeServer({ machines: [machine("old", "default", DaemonStatus.ACTIVE)] });
    mount(transport);

    await waitFor(() => expect(JSON.stringify(world.completions)).toContain("returning_user"));
  });

  it("uses the machine checkout made", async () => {
    const { world, transport } = fakeServer({ eligible: false });
    mount(transport);
    await chooseCloudAndModel();
    await screen.findByText(/confirm and pay|choose how to continue/i);
    await redeemCoupon();
    await pickRepo();

    await clone();

    await cloned(world);
    expect(provisions(world)).toHaveLength(1);
    expect(world.calls).not.toContain("ResumeDaemon");
  });

  it("a double click makes one machine", async () => {
    const { world, transport } = fakeServer();
    mount(transport);
    await chooseCloudAndModel();
    await pickRepo();
    const confirm = await cloneButton();

    fireEvent.click(confirm);
    fireEvent.click(confirm);

    await cloned(world);
    expect(provisions(world)).toEqual([XL]);
  });

  it("trying again after a failed clone makes no second machine", async () => {
    const { world, transport } = fakeServer();
    world.cloneError = new ConnectError("repository is too large", Code.InvalidArgument);
    mount(transport);
    await chooseCloudAndModel();
    await pickRepo();
    await clone();
    await screen.findByText("repository is too large");

    await clone();

    await cloned(world);
    expect(provisions(world)).toEqual([XL]);
    expect(world.calls).not.toContain("ResumeDaemon");
  });

  it("shows why the machine could not be made, and the next click tries again", async () => {
    const { world, transport } = fakeServer();
    world.createError = new ConnectError("you have reached your machine limit", Code.ResourceExhausted);
    mount(transport);
    await chooseCloudAndModel();
    await pickRepo();

    await clone();
    await screen.findByText("you have reached your machine limit");
    expect(world.calls).not.toContain("CreateProjectFromRepo");
    await clone();

    await cloned(world);
    expect(provisions(world)).toEqual([XL, XL]);
  });

  it("tries again when making the machine failed at checkout", async () => {
    const { world, transport } = fakeServer({ eligible: false });
    world.createError = new ConnectError("boom", Code.Internal);
    mount(transport);
    await chooseCloudAndModel();
    await screen.findByText(/confirm and pay|choose how to continue/i);
    await redeemCoupon();
    await pickRepo();
    expect(world.creates).toHaveLength(1);

    await clone();

    await cloned(world);
    expect(provisions(world)).toHaveLength(2);
    expect(screen.queryByText(NO_MACHINE_COPY)).not.toBeInTheDocument();
  });

  it("waits for a late list, says so when it gives up, and doesn't ask twice", async () => {
    const { world, transport } = fakeServer();
    world.listIsLate = true;
    mount(transport);
    await chooseCloudAndModel();
    await pickRepo();
    const confirm = await cloneButton();
    vi.useFakeTimers({ shouldAdvanceTime: true });

    fireEvent.click(confirm);
    await screen.findByRole("button", { name: /starting your machine/i });
    await act(() => vi.advanceTimersByTimeAsync(40_000));
    await screen.findByText(/requested but isn't listed yet/);
    expect(world.calls).toEqual(["CreateDaemon"]);

    // Listed now: the same click goes through, onto a machine not marked gone.
    world.machines = [world.unlisted!];
    world.listIsLate = false;
    await clone();

    await cloned(world);
    expect(provisions(world)).toEqual([XL]);
  });

  it("neither clones nor finishes behind a person who went Back while it waited", async () => {
    const { world, transport } = fakeServer();
    world.listIsLate = true;
    mount(transport);
    await chooseCloudAndModel();
    await pickRepo();
    const confirm = await cloneButton();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    fireEvent.click(confirm);
    await screen.findByRole("button", { name: /starting your machine/i });

    await click(/^back$/i);
    await screen.findByTestId("onboarding-choice-github");
    world.machines = [world.unlisted!];
    await act(() => vi.advanceTimersByTimeAsync(40_000));

    expect(world.calls).toEqual(["CreateDaemon"]);
  });

  // The server's refresh leaves the status alone: the row stays failed until
  // the machine's own events arrive.
  it("says why when a failed machine stays failed, and the next click asks again", async () => {
    const failed = machine("old", "onboarding-daemon", DaemonStatus.FAILED, "image pull failed");
    const { world, transport } = fakeServer({ machines: [failed] });
    world.listIsLate = true;
    mount(transport);
    await chooseCloudAndModel();
    await pickRepo();
    const confirm = await cloneButton();
    vi.useFakeTimers({ shouldAdvanceTime: true });

    fireEvent.click(confirm);
    await screen.findByRole("button", { name: /starting your machine/i });
    await act(() => vi.advanceTimersByTimeAsync(40_000));
    await screen.findByText(/didn't start \(image pull failed\)/);
    expect(world.calls).toEqual(["CreateDaemon"]);

    world.listIsLate = false;
    await clone();

    await cloned(world);
    expect(provisions(world)).toEqual([XL, XL]);
  });

  it("goes through after a reload between paying and checkout finishing", async () => {
    const { world, transport } = fakeServer();
    // The URL as checkout had it: paid, and no commit key or settled flag yet.
    mount(transport, { compute: "cloud_paid", modelProvider: "reliant_credits", computePlanId: "plan_compute_xl" });
    await pickRepo();

    await clone();

    await cloned(world);
    expect(provisions(world)).toEqual([XL]);
  });

  // The commit counts neither state as a usable machine, so the step must not:
  // cloning onto one leaves the repo there while the commit makes another.
  it.each([
    { state: "failed", status: DaemonStatus.FAILED, name: "onboarding-daemon", target: "old" },
    { state: "failed", status: DaemonStatus.FAILED, name: "default", target: "new" },
    { state: "disconnected", status: DaemonStatus.DISCONNECTED, name: "default", target: "new" },
    { state: "disconnected", status: DaemonStatus.DISCONNECTED, name: "onboarding-daemon", target: "old" },
  ])("makes the machine before cloning when the only one is $state, named $name", async ({ status, name, target }) => {
    const { world, transport } = fakeServer({ machines: [machine("old", name, status)] });
    mount(transport);
    await chooseCloudAndModel();
    await pickRepo();

    await clone();

    await cloned(world);
    expect(provisions(world)).toEqual([XL]);
    expect(world.calls.indexOf("CreateDaemon")).toBeLessThan(world.calls.indexOf("CreateProjectFromRepo"));
    expect(world.clonedOn).toBe(target);
  });
});
