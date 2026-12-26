/**
 * The console Overview after a claim finished in the forge shell
 * (`?claimed=`, Claim/useClaimFlow.ts): the claim card leads the page, once,
 * and stays when the claimed environments arrive.
 */
import { render, screen } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";

const world = vi.hoisted(() => ({ search: {} as Record<string, unknown>, navigate: vi.fn(), project: "shop" }));
vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => world.navigate,
  useSearch: () => world.search,
}));
vi.mock("../../Console/consoleContext", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useForgeConsole: () => ({ forgeProject: world.project, projectId: undefined, roster: { isLoading: false, resolvingName: false, envs: [], live: {} } }),
  rosterReadFailed: () => false,
}));
vi.mock("../../../Projects/ProjectSelector", () => ({ useSelectorCatalog: () => ({ catalog: undefined }) }));
vi.mock("../../../Projects/NoAppLanding", () => ({ NoAppLanding: () => <p>no app yet</p> }));
vi.mock("../../../Apps/ClaimedBanner", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  ClaimedBanner: ({ name, inConsole }: { name: string; inConsole?: boolean }) => <p data-testid="claim-card" data-in-console={inConsole}>{name}</p>,
}));

const { OverviewPage } = await import("../WorkloadPages");

beforeEach(() => {
  world.search = {};
  world.project = "shop";
  world.navigate.mockReset();
});

it("shows the claim card for the claimed app, and drops it from the URL without losing it", () => {
  world.search = { claimed: "shop" };
  const view = render(<OverviewPage />);
  expect(screen.getByTestId("claim-card")).toHaveAttribute("data-in-console", "true");
  expect(world.navigate).toHaveBeenCalledWith(expect.objectContaining({ to: ".", replace: true }));

  world.search = {};
  view.rerender(<OverviewPage />);
  expect(screen.getByTestId("claim-card")).toHaveTextContent("shop");
});

it("shows none without a claim, or on another app's page", () => {
  const view = render(<OverviewPage />);
  expect(screen.queryByTestId("claim-card")).toBeNull();
  view.unmount();
  world.search = { claimed: "other" };
  render(<OverviewPage />);
  expect(screen.queryByTestId("claim-card")).toBeNull();
});
