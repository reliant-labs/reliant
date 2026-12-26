/**
 * When the "what is this?" card shows: decided as the page mounts, never on a
 * phone, on fixture data or around a tour, and never taking focus.
 */

import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

const world = vi.hoisted(() => ({ fixtures: false, phone: false, wanted: true, track: vi.fn() }));
const store = vi.hoisted(() => ({ dismiss: vi.fn(), hideAll: vi.fn() }));

vi.mock("@/lib/fixturesConfig", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  isFixtureMode: () => world.fixtures,
}));
vi.mock("@/lib/phoneShape", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  isPhoneViewport: () => world.phone,
}));
vi.mock("@/lib/analytics", () => ({ trackEvent: world.track }));
vi.mock("@/store/sectionIntroStore", async () => {
  const { create } = await import("zustand");
  const useSectionIntroStore = create<{ revision: number; dismiss: (s: string) => void; hideAll: () => void }>((set) => {
    const putAway = () => {
      world.wanted = false;
      set((s) => ({ revision: s.revision + 1 }));
    };
    return {
      revision: 0,
      dismiss: (section) => {
        store.dismiss(section);
        putAway();
      },
      hideAll: () => {
        store.hideAll();
        putAway();
      },
    };
  });
  return { useSectionIntroStore, isSectionIntroWanted: () => world.wanted };
});

const { SectionIntro } = await import("../SectionIntro");
const { useSectionIntroStore } = await import("@/store/sectionIntroStore");

async function renderIntro(path = "/", section: "domains" | "workflows" | null = "domains") {
  const rootRoute = createRootRoute({
    component: () => (
      <>
        <SectionIntro section={section ?? undefined} />
        <p>page body</p>
      </>
    ),
  });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: [path] }) });
  render(<RouterProvider router={router} />);
  await screen.findByText("page body");
  return router;
}

beforeEach(() => {
  Object.assign(world, { fixtures: false, phone: false, wanted: true });
  world.track.mockReset();
  store.dismiss.mockReset();
  store.hideAll.mockReset();
});

describe("SectionIntro", () => {
  it("names the section, links its guide and leaves focus where it was", async () => {
    await renderIntro();

    expect(screen.getByRole("complementary", { name: "Use your own domain" })).toBeInTheDocument();
    expect(screen.getByTestId("learn-link-domains")).toHaveAttribute("href", expect.stringContaining("custom-domains"));
    expect(document.body).toHaveFocus();
    expect(world.track).toHaveBeenCalledWith("section_intro_shown", { section: "domains" });
  });

  it("offers the section's action when it has one", async () => {
    await renderIntro("/", "workflows");
    expect(screen.getByRole("link", { name: "Start a chat" })).toHaveAttribute("href", expect.stringContaining("/new"));
  });

  it.each([
    ["Got it", store.dismiss, "section_intro_dismissed"],
    ["Hide all tips", store.hideAll, "section_intros_hidden"],
  ])("goes away on %s", async (name, action, event) => {
    await renderIntro();
    await userEvent.click(screen.getByRole("button", { name }));

    expect(action).toHaveBeenCalled();
    expect(world.track).toHaveBeenCalledWith(event, { section: "domains" });
    expect(screen.queryByTestId("section-intro")).not.toBeInTheDocument();
  });

  it("never arrives after the page has rendered", async () => {
    world.wanted = false;
    const router = await renderIntro();
    world.wanted = true;
    await act(() => router.navigate({ to: "/", search: { again: 1 } as never }));

    expect(screen.queryByTestId("section-intro")).not.toBeInTheDocument();
  });

  it("comes back on the page on screen when the tips are asked for again", async () => {
    world.wanted = false;
    await renderIntro();
    world.wanted = true;
    act(() => useSectionIntroStore.setState((s) => ({ revision: s.revision + 1 })));

    expect(screen.getByTestId("section-intro")).toBeInTheDocument();
  });

  it.each([
    ["on a phone", () => (world.phone = true), "/"],
    ["on fixture data", () => (world.fixtures = true), "/"],
    ["while a tour is open", () => {}, "/?tour=forge"],
  ])("stays away %s", async (_name, arrange, path) => {
    arrange();
    await renderIntro(path);

    expect(screen.queryByTestId("section-intro")).not.toBeInTheDocument();
    expect(world.track).not.toHaveBeenCalled();
  });

  it("is nothing on a page without one", async () => {
    await renderIntro("/", null);
    expect(screen.queryByTestId("section-intro")).not.toBeInTheDocument();
  });
});
