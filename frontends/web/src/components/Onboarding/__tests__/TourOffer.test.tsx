/**
 * The first-visit tour offer (TourOffer.tsx): a quiet card for a signed-in
 * person with no tour recorded, never on the pages that own the screen.
 * Taking it opens the picker as an in-app pick, with forge selected for
 * someone with no machine; either button records it in the tour store, so
 * it is not offered again.
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { CLAIM_PATH } from "@/lib/claimLink";
import { ACCEPT_INVITE_PATH } from "@/lib/inviteLink";
import { useTourStore } from "@/store/tourStore";

import { noTourRecorded, TourOfferCard } from "../TourOffer";
import { journeyCompletionKey, TOUR_SETTINGS_KEYS } from "../constants";
import { memoryTourStorage, setTourShell, setTourStorage, type TourStorage } from "../tourShell";

const state = vi.hoisted(() => ({
  pathname: "/projects",
  search: {} as Record<string, unknown>,
  navigate: vi.fn(),
  user: { id: "u1" } as { id: string } | null,
  daemons: [] as { status: number }[] | undefined,
  phone: false,
  trackEvent: vi.fn(),
}));

vi.mock("@tanstack/react-router", () => ({
  useLocation: () => ({ pathname: state.pathname }),
  useSearch: () => state.search,
  useNavigate: () => state.navigate,
}));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => state.user }));
vi.mock("@/hooks/useOnboardingQueries", () => ({ useDaemonList: () => ({ data: state.daemons }) }));
vi.mock("@/lib/mobileRedirect", () => ({ isPhoneViewport: () => state.phone }));
vi.mock("@/lib/analytics", () => ({ trackEvent: state.trackEvent }));

let storage: TourStorage;

/** A store loaded with nothing recorded, the way loadState leaves it for a brand-new person. */
async function loadFresh(seed: Record<string, string> = {}) {
  storage = memoryTourStorage();
  for (const [key, value] of Object.entries(seed)) await storage.set(key, value);
  setTourStorage(storage);
  useTourStore.getState().reset();
  await act(async () => {
    await useTourStore.getState().loadState();
  });
}

/** Where the offer's Start sent the person: the `tour` its search updater wrote. */
function startedTour(): unknown {
  const call = state.navigate.mock.calls.at(-1)?.[0] as { search: (prev: Record<string, unknown>) => Record<string, unknown> };
  return call.search({ show: "apps" });
}

beforeEach(async () => {
  state.pathname = "/projects";
  state.search = {};
  state.navigate.mockReset();
  state.user = { id: "u1" };
  state.daemons = [];
  state.phone = false;
  state.trackEvent.mockReset();
  setTourShell(null);
  await loadFresh();
});

describe("<TourOfferCard>", () => {
  it("offers the tour to a fresh person with no machine, with the forge journey selected", () => {
    render(<TourOfferCard />);
    const card = screen.getByTestId("tour-offer");
    expect(card).toHaveTextContent("Take a 2-minute tour");
    expect(card).toHaveTextContent("No machine needed");
    expect(card).toHaveAttribute("data-preselect", "forge");
    // A card on the page, never a dialog.
    expect(screen.queryByRole("dialog")).toBeNull();

    fireEvent.click(screen.getByTestId("tour-offer-start"));
    expect(startedTour()).toEqual({ show: "apps", tour: "pick:menu:forge" });
    expect(state.trackEvent).toHaveBeenCalledWith("onboarding_tour_chosen", { from: "first_visit_offer" });
  });

  it("opens the picker's default for a person with a machine", () => {
    state.daemons = [{ status: DaemonStatus.ACTIVE }];
    render(<TourOfferCard />);
    expect(screen.getByTestId("tour-offer")).toHaveAttribute("data-preselect", "");
    fireEvent.click(screen.getByTestId("tour-offer-start"));
    expect(startedTour()).toEqual({ show: "apps", tour: "pick:menu" });
  });

  it("guesses nothing while the machine list is still loading", () => {
    state.daemons = undefined;
    render(<TourOfferCard />);
    fireEvent.click(screen.getByTestId("tour-offer-start"));
    expect(startedTour()).toEqual({ show: "apps", tour: "pick:menu" });
  });

  it("is gone for good once taken: every journey it offered is recorded shown", async () => {
    const { unmount } = render(<TourOfferCard />);
    await act(async () => {
      fireEvent.click(screen.getByTestId("tour-offer-start"));
    });
    expect(screen.queryByTestId("tour-offer")).toBeNull();
    const forge = useTourStore.getState().journeys.forge;
    expect(forge.current).toBe("shown");
    expect(await storage.get(journeyCompletionKey("forge", forge.version))).toBe("shown");
    unmount();

    // The next load reads it back: still no offer.
    await loadFresh({ [journeyCompletionKey("forge", forge.version)]: "shown" });
    render(<TourOfferCard />);
    expect(screen.queryByTestId("tour-offer")).toBeNull();
  });

  it("is gone for good once dismissed: the tour is ended as dismissing the picker ends it", async () => {
    render(<TourOfferCard />);
    await act(async () => {
      fireEvent.click(screen.getByTestId("tour-offer-dismiss"));
    });
    expect(screen.queryByTestId("tour-offer")).toBeNull();
    expect(state.navigate).not.toHaveBeenCalled();
    expect(useTourStore.getState().hasCompletedOnboarding).toBe(true);
    expect(await storage.get(TOUR_SETTINGS_KEYS.COMPLETED)).toBe("true");
    expect(state.trackEvent).toHaveBeenCalledWith("journey_skipped", { journey: "none", step: "offer" });
  });

  it("is not offered to someone with any tour recorded", async () => {
    const forgeVersion = useTourStore.getState().journeys.forge.version;
    const recorded: Record<string, string>[] = [
      { [TOUR_SETTINGS_KEYS.COMPLETED]: "true" },
      { [journeyCompletionKey("forge", forgeVersion)]: "skipped" },
      { [journeyCompletionKey("forge", forgeVersion)]: "completed" },
      { [journeyCompletionKey("forge", 1)]: "completed" },
      { [TOUR_SETTINGS_KEYS.LAST_JOURNEY]: "workflows" },
      { [TOUR_SETTINGS_KEYS.RESUME]: "forge:fg-intro" },
    ];
    for (const seed of recorded) {
      await loadFresh(seed);
      const { unmount } = render(<TourOfferCard />);
      expect(screen.queryByTestId("tour-offer"), JSON.stringify(seed)).toBeNull();
      unmount();
    }
  });

  it("is not offered on the pages that own the screen", () => {
    for (const pathname of ["/onboarding", "/onboarding/model", CLAIM_PATH, ACCEPT_INVITE_PATH]) {
      state.pathname = pathname;
      const { unmount } = render(<TourOfferCard />);
      expect(screen.queryByTestId("tour-offer"), pathname).toBeNull();
      unmount();
    }
  });

  it("waits for the tour store, and stays away while signed out, on a phone, in the forge shell or with a tour open", () => {
    const hidden = (label: string) => {
      const { unmount } = render(<TourOfferCard />);
      expect(screen.queryByTestId("tour-offer"), label).toBeNull();
      unmount();
    };
    useTourStore.setState({ isInitialized: false });
    hidden("store not loaded");
    useTourStore.setState({ isInitialized: true });

    state.user = null;
    hidden("signed out");
    state.user = { id: "u1" };

    state.phone = true;
    hidden("phone");
    state.phone = false;

    setTourShell("forge");
    hidden("forge shell");
    setTourShell(null);

    state.search = { tour: "pick:menu" };
    hidden("tour open");
    state.search = {};

    render(<TourOfferCard />);
    expect(screen.getByTestId("tour-offer")).toBeInTheDocument();
  });
});

describe("noTourRecorded", () => {
  it("reads every journey's record, not just the current one", () => {
    const base = useTourStore.getState();
    expect(noTourRecorded(base)).toBe(true);
    expect(noTourRecorded({ ...base, journeys: { ...base.journeys, workflows: { ...base.journeys.workflows, completedOlder: true } } })).toBe(false);
    expect(noTourRecorded({ ...base, journeys: { ...base.journeys, demo: { ...base.journeys.demo, current: "shown" } } })).toBe(false);
  });
});
