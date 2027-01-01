/**
 * "Connect Claude or another AI", above the new-chat composer: shown only when
 * both reads have answered that there is nothing to answer with.
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  statuses: {} as { data?: { providers: { configured: boolean }[] }; isError?: boolean },
  pending: null as string | null,
  openModal: vi.fn(),
  trackEvent: vi.fn(),
}));

vi.mock("@/hooks/settings-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/settings-queries")>()),
  useProviderStatuses: () => mocks.statuses,
}));
vi.mock("@/lib/pendingProvider", () => ({
  readPendingProvider: async () => mocks.pending,
  clearPendingProvider: async () => undefined,
}));
vi.mock("@/store/modalStore", () => ({
  useModalStore: (select: (s: { openModal: typeof mocks.openModal }) => unknown) => select({ openModal: mocks.openModal }),
}));
vi.mock("@/lib/analytics", () => ({ trackEvent: mocks.trackEvent }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => null }));
// No snapshot, and no load to start.
vi.mock("@/lib/changesStore", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/changesStore")>()),
  changesStore: () => null,
  startChanges: async () => undefined,
}));

import { useGlobalDataStore } from "@/store/globalDataStore";

import { ConnectAiPrompt, PendingProviderBanner } from "../PendingProviderBanner";

const PROMPT = "connect-ai-prompt";
const settle = () => new Promise((resolve) => setTimeout(resolve, 20));
const models = (count: number) =>
  Array.from({ length: count }, (_, i) => ({ id: `m${i}`, name: "m", provider: "p", capabilities: [], tags: [] }));

beforeEach(() => {
  vi.clearAllMocks();
  mocks.statuses = { data: { providers: [{ configured: false }] }, isError: false };
  mocks.pending = null;
  useGlobalDataStore.setState({ isInitialized: true, modelsLoading: false, modelsError: null, models: [] });
});

describe("ConnectAiPrompt", () => {
  it("offers the setup dialog when nothing can answer, and tracks shown and clicked", async () => {
    render(<ConnectAiPrompt />);

    const connect = await screen.findByRole("button", { name: "Connect Claude or another AI" });
    // Sent by an effect, which React runs after the button is there.
    await waitFor(() => expect(mocks.trackEvent.mock.calls).toEqual([["connect_ai_prompt_shown"]]));
    fireEvent.click(connect);

    expect(mocks.openModal).toHaveBeenCalledWith("api-key-setup");
    expect(mocks.trackEvent.mock.calls).toEqual([["connect_ai_prompt_shown"], ["connect_ai_prompt_clicked"]]);
  });

  it.each([
    ["the statuses are loading", () => (mocks.statuses = {})],
    ["the status read failed", () => (mocks.statuses = { isError: true })],
    ["a refetch of the statuses failed", () => (mocks.statuses = { ...mocks.statuses, isError: true })],
    ["a provider is configured", () => (mocks.statuses = { data: { providers: [{ configured: true }] }, isError: false })],
    ["the models are not listed yet", () => useGlobalDataStore.setState({ isInitialized: false })],
    ["the model list is loading", () => useGlobalDataStore.setState({ modelsLoading: true })],
    ["the model list failed", () => useGlobalDataStore.setState({ modelsError: "boom" })],
    // An org's keys and a machine's local models are in the list and not in the statuses.
    ["there is a model to run on", () => useGlobalDataStore.setState({ models: models(1) })],
  ])("shows nothing while %s", async (_name, arrange) => {
    arrange();
    render(<ConnectAiPrompt />);
    await settle();

    expect(screen.queryByTestId(PROMPT)).toBeNull();
    expect(mocks.trackEvent).not.toHaveBeenCalled();
  });

  it("shows nothing while hidden by its host", async () => {
    render(<ConnectAiPrompt hidden />);
    await settle();

    expect(screen.queryByTestId(PROMPT)).toBeNull();
  });

  it("leaves a deferred sign-in to the banner that offers it", async () => {
    mocks.pending = "claude";
    render(
      <>
        <PendingProviderBanner />
        <ConnectAiPrompt />
      </>,
    );

    expect(await screen.findByTestId("pending-provider-banner")).toBeInTheDocument();
    await settle();
    expect(screen.queryByTestId(PROMPT)).toBeNull();
  });

  it("offers a deferred sign-in's way in where there is no banner", async () => {
    mocks.pending = "claude";
    render(<ConnectAiPrompt />);

    expect(await screen.findByTestId(PROMPT)).toBeInTheDocument();
  });

  it("shows beside a banner that has nothing to offer", async () => {
    render(
      <>
        <PendingProviderBanner />
        <ConnectAiPrompt />
      </>,
    );

    await waitFor(() => expect(screen.getByTestId(PROMPT)).toBeInTheDocument());
  });
});
