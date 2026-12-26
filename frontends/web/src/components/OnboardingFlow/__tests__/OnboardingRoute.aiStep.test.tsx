/**
 * A machine with no AI must not end onboarding.
 *
 * The desktop app connects its machine by itself, before the wizard has shown a
 * step. The returning-user heal read that machine as "already set up" and left,
 * ahead of the step that connects an AI, so the first message was refused with
 * "no API keys configured".
 *
 * Real route, page, step derivation and machine step: the claim is where the
 * user ends up, not what one hook returns.
 */
import { act, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";

const router = vi.hoisted(() => {
  let search: Record<string, unknown> = {};
  const listeners = new Set<() => void>();
  return {
    get: () => search,
    reset: () => {
      search = {};
    },
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    navigate: vi.fn((options: { to?: string; search?: unknown }) => {
      if (options.to !== "/onboarding") return;
      const next = options.search;
      search = typeof next === "function" ? next(search) : (next as Record<string, unknown>);
      listeners.forEach((listener) => listener());
    }),
  };
});
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => router.navigate,
  useSearch: () => useSyncExternalStore(router.subscribe, router.get),
}));

const mocks = vi.hoisted(() => ({
  daemons: [] as unknown[],
  providers: { data: undefined as { providers: { configured: boolean }[] } | undefined, isError: false },
  complete: vi.fn(),
}));

vi.mock("@/hooks/useOnboardingQueries", () => ({
  useCurrentUser: () => ({
    data: { id: "user-1", onboardingCompleted: false, createdAtMs: Date.UTC(2026, 0, 10) },
    isLoading: false,
  }),
  useDaemonList: () => ({ data: mocks.daemons, isLoading: false }),
  useCompleteOnboarding: () => ({ mutate: mocks.complete }),
  useCloudEligibility: () => ({ eligible: false, isLoading: false, refetch: vi.fn() }),
}));
vi.mock("@/hooks/settings-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/settings-queries")>()),
  useProviderStatuses: () => mocks.providers,
}));
vi.mock("@/hooks/useDaemonStatus", () => ({
  useDaemonStatus: () => ({ daemons: mocks.daemons, activeDaemon: mocks.daemons[0], loading: false, refresh: vi.fn() }),
}));
vi.mock("@/hooks/useBundledDaemonPending", () => ({ useBundledDaemonPending: () => false }));
vi.mock("@/hooks/useCloudBillingQueries", () => ({ usePlans: () => ({ data: { plans: [] }, isLoading: false }) }));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("../useOnboardingFacts", () => ({
  useOnboardingFacts: () => ({ computeEligible: false, walletFunded: false, reliantBillingAvailable: true }),
}));
vi.mock("../OnboardingEscapeHatch", () => ({ OnboardingEscapeHatch: () => null }));
// The machine step is real; the model step is a marker.
vi.mock("../steps", async () => {
  const { registerStepComponents } = await import("../stepConfig");
  const { ComputeStep } = await import("../steps/ComputeStep");
  registerStepComponents({ compute: ComputeStep, model: () => <div data-testid="model-step" /> });
  return {};
});

import { useGlobalDataStore } from "@/store/globalDataStore";

import { OnboardingRoute } from "../OnboardingRoute";
import { AI_PROVIDER_READ_BUDGET_MS } from "../useReturningUserHeal";

const machine = {
  daemonId: "d1",
  status: DaemonStatus.ACTIVE,
  createdAt: { seconds: BigInt(Math.floor(Date.UTC(2026, 0, 11) / 1000)) },
} as unknown as DaemonInfo;

const statuses = (configured: boolean) => ({ data: { providers: [{ configured }] }, isError: false });
/** The model list, settled, with one model served by each driver named. */
const listModels = (...drivers: string[]) =>
  useGlobalDataStore.setState({
    isInitialized: true,
    modelsLoading: false,
    models: drivers.map((driverId) => ({ id: `m@${driverId}`, name: "m", provider: driverId, driverId, capabilities: [], tags: [] })),
  });

function renderRoute() {
  const client = new QueryClient();
  const tree = () => (
    <QueryClientProvider client={client}>
      <OnboardingRoute />
    </QueryClientProvider>
  );
  const view = render(tree());
  return { rerender: () => view.rerender(tree()) };
}

const settle = () => act(() => new Promise<void>((resolve) => setTimeout(resolve, 20)));

beforeEach(() => {
  vi.clearAllMocks();
  sessionStorage.clear();
  router.reset();
  mocks.daemons = [machine];
  mocks.providers = statuses(false);
  listModels();
});

describe("OnboardingRoute — a machine but no AI", () => {
  it("goes on to the model step and is not completed", async () => {
    renderRoute();

    expect(await screen.findByTestId("model-step")).toBeInTheDocument();
    await settle();
    expect(mocks.complete).not.toHaveBeenCalled();
    expect(router.get().plan).toMatchObject({ compute: "local_daemon" });
  });

  it("is not ended by the AI the model step connects", async () => {
    const view = renderRoute();
    await screen.findByTestId("model-step");

    mocks.providers = statuses(true);
    view.rerender();
    await settle();

    expect(mocks.complete).not.toHaveBeenCalled();
  });

  it("still heals a machine with an AI", async () => {
    mocks.providers = statuses(true);
    renderRoute();
    await settle();

    expect(mocks.complete).toHaveBeenCalledTimes(1);
  });

  // An org's keys are not among the person's providers: only the model list has them.
  it("heals a machine whose AI is the org's", async () => {
    listModels("anthropic");
    renderRoute();
    await settle();

    expect(mocks.complete).toHaveBeenCalledTimes(1);
  });

  it("does not count a local model, which the default model cannot run on", async () => {
    listModels("local");
    renderRoute();

    expect(await screen.findByTestId("model-step")).toBeInTheDocument();
    expect(mocks.complete).not.toHaveBeenCalled();
  });

  it("waits for the model list before calling someone without AI", async () => {
    useGlobalDataStore.setState({ isInitialized: false });
    const view = renderRoute();
    await settle();
    expect(screen.queryByRole("dialog", { name: "Onboarding setup" })).toBeNull();

    act(() => listModels("anthropic"));
    view.rerender();
    await settle();

    expect(mocks.complete).toHaveBeenCalledTimes(1);
  });

  it("shows no step, and decides nothing, while the providers load", async () => {
    mocks.providers = { data: undefined, isError: false };
    const view = renderRoute();
    await settle();

    expect(screen.queryByRole("dialog", { name: "Onboarding setup" })).toBeNull();
    expect(mocks.complete).not.toHaveBeenCalled();

    mocks.providers = statuses(true);
    view.rerender();
    await settle();

    expect(mocks.complete).toHaveBeenCalledTimes(1);
  });

  it("goes on without healing when the providers cannot be read, even once they can", async () => {
    mocks.providers = { data: undefined, isError: true };
    const view = renderRoute();

    expect(await screen.findByTestId("model-step")).toBeInTheDocument();

    mocks.providers = statuses(true);
    view.rerender();
    await settle();

    expect(mocks.complete).not.toHaveBeenCalled();
  });

  it("stops waiting for a provider read that never answers, without healing", async () => {
    vi.useFakeTimers();
    try {
      mocks.providers = { data: undefined, isError: false };
      renderRoute();
      await act(() => vi.advanceTimersByTimeAsync(AI_PROVIDER_READ_BUDGET_MS));

      expect(screen.getByRole("dialog", { name: "Onboarding setup" })).toBeInTheDocument();
      expect(mocks.complete).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });
});
