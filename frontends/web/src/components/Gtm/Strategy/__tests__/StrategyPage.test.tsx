// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Strategies over GtmService (a mock transport): the org's strategies
 * by status tab, with rejected and archived behind a toggle; each card's
 * source, play, evidence and tailoring, and a person's moves on the revision
 * on screen; one strategy with its campaigns, its tailor answers (an unsaved
 * answer survives a revision bump), a new strategy; and the first run, the
 * library's twelve plays to add from. The library: Fits my business by
 * default with Show all beside it, the filters sent to ListStrategyLibrary,
 * the hint to set the business profile, an entry's detail (why it works,
 * tailor questions, suggested workflow), and "Add as strategy" with its
 * tailor answers and an optional first campaign, never twice. The library
 * entries here are made-up.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  GtmBusinessModel,
  GtmBusinessType,
  GtmCampaignSchema,
  GtmEvidenceSchema,
  GtmPositioningSchema,
  GtmStrategyCategory,
  GtmStrategyLibraryEntrySchema,
  GtmStrategySchema,
  GtmStrategySource,
  GtmStrategyStatus,
  GtmTailorAnswerSchema,
  type ListStrategyLibraryRequest,
  type UpdateStrategyRequest,
  type UseLibraryStrategyRequest,
} from "@/gen/reliant/v1/gtm_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { FIRST_RUN_SIZE, TAILOR_ANSWER_MAX } from "../AddFromLibrary";
import { entryFacets, entryFits } from "../Library";
import { strategyTabOf, summaryOf } from "../Strategies";
import { StrategyView } from "../StrategyPage";

const toasts = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn(), info: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toasts }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const active = create(GtmStrategySchema, {
  id: "str-1",
  orgId: TEST_ORG,
  name: "Developer-led growth",
  goalMd: "Win developers who try things from the terminal.",
  targetMetric: "500 weekly active teams",
  periodStart: "2026-10-01",
  periodEnd: "2027-03-31",
  status: GtmStrategyStatus.ACTIVE,
  category: GtmStrategyCategory.LAUNCHES_PR,
  revision: 4,
});
const draft = create(GtmStrategySchema, {
  id: "str-2",
  orgId: TEST_ORG,
  name: "Office hours",
  status: GtmStrategyStatus.PROPOSED,
  source: GtmStrategySource.AGENT,
  category: GtmStrategyCategory.COMMUNITY_EVENTS,
  libraryKey: "sample-local-meetup",
  evidence: [create(GtmEvidenceSchema, { title: "Docs visits (sample)", url: "https://analytics.example/r/1" })],
  tailorAnswers: [create(GtmTailorAnswerSchema, { question: "Where do your users gather?", answer: "Two coworking spaces." })],
  suggestedWorkflowMd: "Each month, draft the invitation for a person to approve.",
  revision: 1,
});
const rejected = create(GtmStrategySchema, { id: "str-3", orgId: TEST_ORG, name: "Billboards", status: GtmStrategyStatus.REJECTED, source: GtmStrategySource.HUMAN, revision: 2 });
const campaign = create(GtmCampaignSchema, { id: "cmp-1", orgId: TEST_ORG, strategyId: "str-1", name: "Sites launch" });

const shipDaily = create(GtmStrategyLibraryEntrySchema, {
  key: "sample-ship-daily",
  name: "Ship something daily",
  category: GtmStrategyCategory.LAUNCHES_PR,
  summaryMd: "Ship one small thing a day for a week.",
  whyItWorksMd: "Five reasons to talk about you in one week.",
  stages: ["launch"],
  objective: "awareness",
  effort: "medium",
  cost: "free",
  signalDays: 7,
  tailorQuestions: ["What five small things could ship this month?", "Who would share a daily update?"],
  suggestedWorkflowMd: "Each morning of launch week, draft the day's post from the changelog for a person to approve.",
  kpis: ["Sign-ups during the week"],
});
const meetup = create(GtmStrategyLibraryEntrySchema, {
  key: "sample-local-meetup",
  name: "Host a local meetup",
  category: GtmStrategyCategory.COMMUNITY_EVENTS,
  summaryMd: "A monthly evening for people who use tools like yours.",
  businessTypes: [GtmBusinessType.DEVELOPER_TOOLS],
  businessModels: [GtmBusinessModel.FREE_OSS],
  effort: "high",
  cost: "low",
});

const reads = {
  "GtmService.ListStrategies": { response: { strategies: [draft, active, rejected] } },
  "GtmService.GetStrategy": { response: { strategy: active, campaigns: [campaign] } },
  "GtmService.ListStrategyLibrary": { response: { entries: [shipDaily, meetup] } },
  "GtmService.GetPositioning": { response: { positioning: create(GtmPositioningSchema, { orgId: TEST_ORG, businessType: GtmBusinessType.B2B_SAAS, revision: 1 }) } },
  "GtmService.GetStrategyLibraryEntry": { response: { entry: shipDaily } },
};

const at = (search = "") => ({ path: `/gtm/strategy${search}`, routePath: "/gtm/strategy" });

describe("Strategies", () => {
  it("opens on Proposed while proposals wait, counts each tab, and moves between them on the URL", async () => {
    expect(strategyTabOf(undefined, [draft, active])).toBe("proposed");
    expect(strategyTabOf(undefined, [active])).toBe("active");
    expect(strategyTabOf("done", [draft])).toBe("done");
    const { router } = renderGtm(<StrategyView />, reads, at());
    const list = await screen.findByTestId("gtm-strategies");
    expect(await within(list).findByRole("article", { name: "Office hours" })).toBeInTheDocument();
    expect(within(list).queryByRole("article", { name: "Developer-led growth" })).not.toBeInTheDocument();
    expect(within(list).getByRole("tab", { name: /Proposed/ })).toHaveAttribute("aria-selected", "true");
    fireEvent.click(within(list).getByRole("tab", { name: /Active/ }));
    await waitFor(() => expect(router.state.location.search).toEqual(expect.objectContaining({ tab: "active" })));
    expect(await within(list).findByRole("article", { name: "Developer-led growth" })).toBeInTheDocument();
    expect(within(list).getByText("Target: 500 weekly active teams")).toBeInTheDocument();
    fireEvent.click(within(list).getByRole("tab", { name: /Done/ }));
    expect(await within(list).findByTestId("gtm-strategies-tab-empty")).toBeInTheDocument();
  });

  it("sums a card up by its goal, else its body's first paragraph", () => {
    expect(summaryOf({ goalMd: " Win developers. ", bodyMd: "ignored" })).toBe("Win developers.");
    expect(summaryOf({ goalMd: "", bodyMd: "# How to read a roast date\n\nThe rest." })).toBe("How to read a roast date");
    expect(summaryOf({ goalMd: "", bodyMd: "One line\nwrapped.\n\nSecond." })).toBe("One line wrapped.");
  });

  it("keeps rejected and archived strategies behind a toggle", async () => {
    renderGtm(<StrategyView />, reads, at());
    const list = await screen.findByTestId("gtm-strategies");
    await within(list).findByRole("article", { name: "Office hours" });
    expect(within(list).queryByRole("article", { name: "Billboards" })).not.toBeInTheDocument();
    fireEvent.click(within(list).getByRole("switch", { name: /Show rejected & archived \(1\)/ }));
    expect(await within(list).findByRole("article", { name: "Billboards" })).toBeInTheDocument();
  });

  it("shows a card's source, the play it came from, its evidence and tailoring", async () => {
    renderGtm(<StrategyView />, { ...reads, "GtmService.GetStrategyLibraryEntry": { response: { entry: meetup } } }, at());
    const card = await screen.findByRole("article", { name: "Office hours" });
    expect(within(card).getByText("Agent")).toBeInTheDocument();
    expect(within(card).getByText("Community & events")).toBeInTheDocument();
    expect(await within(card).findByRole("link", { name: "Host a local meetup" })).toHaveAttribute("href", "/gtm/strategy?view=library&entry=sample-local-meetup");
    expect(within(card).getByRole("link", { name: /Docs visits \(sample\)/ })).toHaveAttribute("href", "https://analytics.example/r/1");
    expect(within(card).getByText("Two coworking spaces.")).toBeInTheDocument();
    expect(within(within(card).getByTestId("gtm-suggested-workflow")).getByRole("button", { name: "Create this workflow" })).toBeInTheDocument();
  });

  it("lets a person activate or reject a proposal from its card, on the revision on screen", async () => {
    const update = vi.fn(() => ({ strategy: { ...draft, status: GtmStrategyStatus.ACTIVE, revision: 2 } }));
    renderGtm(<StrategyView />, { ...reads, "GtmService.UpdateStrategy": update }, at());
    const card = await screen.findByRole("article", { name: "Office hours" });
    expect(within(card).queryByRole("button", { name: "Mark done: Office hours" })).not.toBeInTheDocument();
    fireEvent.click(within(card).getByRole("button", { name: "Activate: Office hours" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "str-2", expectedRevision: 1, status: GtmStrategyStatus.ACTIVE })));
    fireEvent.click(within(card).getByRole("button", { name: "Reject: Office hours" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: "str-2", status: GtmStrategyStatus.REJECTED })));
  });

  it("shows one strategy with its campaigns, and a person's status moves on the revision on screen", async () => {
    const update = vi.fn(() => ({ strategy: { ...active, status: GtmStrategyStatus.DONE } }));
    renderGtm(<StrategyView />, { ...reads, "GtmService.UpdateStrategy": update }, at("?strategy=str-1"));
    const detail = await screen.findByTestId("gtm-strategy-detail");
    expect(within(detail).getByRole("link", { name: "Sites launch" })).toBeInTheDocument();
    const status = within(detail).getByTestId("gtm-strategy-status");
    expect(within(status).queryByRole("button", { name: /^Activate/ })).not.toBeInTheDocument();
    expect(within(detail).getByText("Only a person")).toBeInTheDocument();
    fireEvent.click(within(status).getByRole("button", { name: "Mark done: Developer-led growth" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "str-1", expectedRevision: 4, status: GtmStrategyStatus.DONE }));
  });

  it("asks the play's tailor questions, keeps an unsaved answer through a revision bump, and saves on the current revision", async () => {
    let server = create(GtmStrategySchema, { ...draft, revision: 1 });
    const update = vi.fn((req: unknown) => {
      const r = req as UpdateStrategyRequest;
      if (r.status) {
        // Someone else's move: a new revision, with another answer changed.
        server = create(GtmStrategySchema, {
          ...server,
          status: r.status,
          revision: 2,
          tailorAnswers: [create(GtmTailorAnswerSchema, { question: "Where do your users gather?", answer: "Three coworking spaces." })],
        });
      } else server = create(GtmStrategySchema, { ...server, revision: server.revision + 1 });
      return { strategy: server };
    });
    const meetupQs = create(GtmStrategyLibraryEntrySchema, { ...meetup, tailorQuestions: ["Where do your users gather?", "Who would speak?"] });
    renderGtm(
      <StrategyView />,
      { ...reads, "GtmService.GetStrategy": () => ({ strategy: server, campaigns: [] }), "GtmService.GetStrategyLibraryEntry": { response: { entry: meetupQs } }, "GtmService.UpdateStrategy": update },
      at("?strategy=str-2"),
    );
    const tailor = await screen.findByTestId("gtm-strategy-tailor");
    const speak = await within(tailor).findByLabelText("Who would speak?");
    expect(speak).toHaveAttribute("maxLength", String(TAILOR_ANSWER_MAX));
    expect(within(tailor).getByTestId("gtm-strategy-tailor-hint")).toHaveTextContent("Clear an answer and save to remove it.");
    const save = within(tailor).getByRole("button", { name: "Save answers" });
    expect(save).toBeDisabled();
    fireEvent.change(speak, { target: { value: "  Our founder.  " } });
    expect(save).toBeEnabled();
    // A status move bumps the revision; the typed answer stays, the other box follows the server.
    fireEvent.click(within(screen.getByTestId("gtm-strategy-status")).getByRole("button", { name: "Activate: Office hours" }));
    await waitFor(() => expect(within(tailor).getByLabelText("Where do your users gather?")).toHaveValue("Three coworking spaces."));
    expect(within(tailor).getByLabelText("Who would speak?")).toHaveValue("  Our founder.  ");
    fireEvent.click(within(tailor).getByRole("button", { name: "Save answers" }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    expect(update.mock.calls[1]![0]).toEqual(
      expect.objectContaining({
        id: "str-2",
        expectedRevision: 2,
        tailorAnswers: expect.objectContaining({
          answers: [
            expect.objectContaining({ question: "Where do your users gather?", answer: "Three coworking spaces." }),
            expect.objectContaining({ question: "Who would speak?", answer: "Our founder." }),
          ],
        }),
      }),
    );
  });

  it("after a conflict, edits the strategy as it is now: only what changed, on the current revision", async () => {
    let server = active;
    const update = vi.fn((req: unknown) => {
      if ((req as UpdateStrategyRequest).expectedRevision === 4) {
        server = create(GtmStrategySchema, { ...active, targetMetric: "800 weekly active teams", revision: 5 });
        throw new ConnectError("revision moved", Code.Aborted);
      }
      return { strategy: server };
    });
    renderGtm(
      <StrategyView />,
      { ...reads, "GtmService.GetStrategy": () => ({ strategy: server, campaigns: [campaign] }), "GtmService.UpdateStrategy": update },
      at("?strategy=str-1"),
    );
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    fireEvent.change(within(await screen.findByTestId("gtm-strategy-form")).getByLabelText("Name"), { target: { value: "Renamed" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(toasts.warning).toHaveBeenCalled());
    // The re-read moved it to revision 5: the form shows the other change, not the stale fields.
    await waitFor(() => expect(within(screen.getByTestId("gtm-strategy-form")).getByLabelText("Target")).toHaveValue("800 weekly active teams"));
    expect(within(screen.getByTestId("gtm-strategy-form")).getByLabelText("Name")).toHaveValue("Developer-led growth");
    fireEvent.change(within(screen.getByTestId("gtm-strategy-form")).getByLabelText("Category"), { target: { value: String(GtmStrategyCategory.UNSPECIFIED) } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    const second = (update.mock.calls[1] as unknown[])[0] as UpdateStrategyRequest;
    expect(second).toEqual(expect.objectContaining({ expectedRevision: 5, category: GtmStrategyCategory.UNSPECIFIED }));
    // Clearing the category is sent; the untouched fields are not.
    expect(second.name).toBeUndefined();
    expect(second.targetMetric).toBeUndefined();
  });

  it("says a read failed, with a retry, rather than that the strategy is gone", async () => {
    renderGtm(<StrategyView />, { ...reads, "GtmService.GetStrategy": { error: new ConnectError("down", Code.Unavailable) } }, at("?strategy=str-1"));
    expect(await screen.findByText("Couldn't load this strategy")).toBeInTheDocument();
    expect(screen.queryByText("Strategy not found")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
  });

  it("writes a new strategy, a proposal", async () => {
    const createS = vi.fn(() => ({ strategy: { ...draft, id: "str-9" } }));
    renderGtm(<StrategyView />, { ...reads, "GtmService.CreateStrategy": createS }, at());
    fireEvent.click(await screen.findByRole("button", { name: "New strategy" }));
    const form = await screen.findByTestId("gtm-strategy-form");
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Partner launch" } });
    fireEvent.change(within(form).getByLabelText("Category"), { target: { value: String(GtmStrategyCategory.PARTNERSHIPS_DISTRIBUTION) } });
    fireEvent.click(screen.getByRole("button", { name: "Create strategy" }));
    await waitFor(() => expect(createS).toHaveBeenCalled());
    expect(createS).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, name: "Partner launch", category: GtmStrategyCategory.PARTNERSHIPS_DISTRIBUTION }));
  });
});

describe("the first run", () => {
  const twelve = Array.from({ length: FIRST_RUN_SIZE }, (_, i) =>
    create(GtmStrategyLibraryEntrySchema, { key: `play-${i + 1}`, name: `Play ${i + 1}`, category: GtmStrategyCategory.LAUNCHES_PR, summaryMd: `Why play ${i + 1} works.`, tailorQuestions: ["Who is it for?", "When?"] }),
  );
  const empty = { ...reads, "GtmService.ListStrategies": { response: { strategies: [] } } };

  it("offers twelve library plays that fit, Ask the agent, New strategy, and the whole library", async () => {
    const lib = vi.fn(() => ({ entries: twelve }));
    renderGtm(<StrategyView />, { ...empty, "GtmService.ListStrategyLibrary": lib }, at());
    const first = await screen.findByTestId("gtm-strategies-first-run");
    expect(await within(first).findAllByTestId("gtm-library-strip-card")).toHaveLength(FIRST_RUN_SIZE);
    expect(lib).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, diverse: true, fitsMyBusiness: true, pageSize: FIRST_RUN_SIZE }));
    expect(within(first).getByRole("button", { name: "Ask the agent" })).toBeInTheDocument();
    expect(within(first).getByRole("button", { name: "New strategy" })).toBeInTheDocument();
    expect(within(first).getByRole("link", { name: "Browse the strategy library" })).toHaveAttribute("href", "/gtm/strategy?view=library");
    expect(screen.queryByRole("tablist")).not.toBeInTheDocument();
  });

  it("adds a play as a strategy, with only the answered tailor questions, and opens it", async () => {
    const use = vi.fn(() => ({ strategy: { ...draft, id: "str-new", source: GtmStrategySource.HUMAN } }));
    const { router } = renderGtm(<StrategyView />, { ...empty, "GtmService.ListStrategyLibrary": { response: { entries: twelve } }, "GtmService.UseLibraryStrategy": use }, at());
    fireEvent.click(await screen.findByRole("button", { name: "Add as strategy: Play 3" }));
    const dialog = await screen.findByTestId("gtm-add-from-library");
    const who = within(dialog).getByLabelText("Who is it for?");
    expect(who).toHaveAttribute("maxLength", String(TAILOR_ANSWER_MAX));
    fireEvent.change(who, { target: { value: " Home brewers. " } });
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Add as strategy" }));
    await waitFor(() => expect(use).toHaveBeenCalled());
    const req = (use.mock.calls[0] as unknown[])[0] as UseLibraryStrategyRequest;
    expect(req).toEqual(expect.objectContaining({ orgId: TEST_ORG, libraryKey: "play-3", createFirstCampaign: false }));
    expect(req.tailorAnswers).toEqual([expect.objectContaining({ question: "Who is it for?", answer: "Home brewers." })]);
    await waitFor(() => expect(router.state.location.search).toEqual(expect.objectContaining({ strategy: "str-new" })));
  });

  it("says when the library cannot be read, with a retry", async () => {
    const lib = vi.fn(() => {
      throw new ConnectError("down", Code.Unavailable);
    });
    renderGtm(<StrategyView />, { ...empty, "GtmService.ListStrategyLibrary": lib }, at());
    const strip = await screen.findByTestId("gtm-library-strip");
    expect(await within(strip).findByRole("alert")).toHaveTextContent("The library could not be read.");
    fireEvent.click(within(strip).getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(lib).toHaveBeenCalledTimes(2));
  });
});

describe("the library", () => {
  const lastReq = (list: { mock: { calls: unknown[][] } }) => list.mock.calls[list.mock.calls.length - 1]![0] as ListStrategyLibraryRequest;

  it("opens on what fits the business, with Show all, and sends every filter to the service, keeping them on the URL", async () => {
    const list = vi.fn(() => ({ entries: [shipDaily, meetup] }));
    const { router } = renderGtm(<StrategyView />, { ...reads, "GtmService.ListStrategyLibrary": list }, at("?view=library"));
    const lib = await screen.findByTestId("gtm-library");
    expect(await within(lib).findByRole("heading", { name: "Ship something daily" })).toBeInTheDocument();
    // One choice: a radio group, Fits my business checked.
    const which = within(lib).getByRole("radiogroup", { name: "Which entries" });
    expect(within(which).getByRole("radio", { name: "Fits my business" })).toHaveAttribute("aria-checked", "true");
    expect(lastReq(list)).toEqual(expect.objectContaining({ orgId: TEST_ORG, fitsMyBusiness: true, categories: [], businessModels: [], businessTypes: [] }));
    // No prune banner or import history: the library is built in.
    expect(screen.queryByTestId("gtm-prune-requests")).not.toBeInTheDocument();
    expect(screen.queryByTestId("gtm-import-history")).not.toBeInTheDocument();

    // Arrow keys move the choice, as a radio group's do.
    fireEvent.keyDown(within(which).getByRole("radio", { name: "Fits my business" }), { key: "ArrowRight" });
    await waitFor(() => expect(lastReq(list).fitsMyBusiness).toBe(false));
    expect(within(which).getByRole("radio", { name: "Show all" })).toHaveAttribute("aria-checked", "true");
    expect(within(within(lib).getByRole("group", { name: "Category" })).getAllByRole("button")).toHaveLength(13);
    fireEvent.click(within(lib).getByRole("button", { name: "Community & events" }));
    fireEvent.click(within(within(lib).getByRole("group", { name: "Business model" })).getByRole("button", { name: "Subscription" }));
    fireEvent.click(within(within(lib).getByRole("group", { name: "Business model" })).getByRole("button", { name: "Freemium" }));
    fireEvent.change(within(lib).getByLabelText("Business type"), { target: { value: String(GtmBusinessType.DEVELOPER_TOOLS) } });
    fireEvent.change(within(lib).getByLabelText("Stage"), { target: { value: "launch" } });
    fireEvent.change(within(lib).getByLabelText("Effort"), { target: { value: "low" } });
    fireEvent.change(within(lib).getByLabelText("Cost"), { target: { value: "free" } });
    fireEvent.change(within(lib).getByPlaceholderText("Search the library"), { target: { value: "meetup" } });
    await waitFor(() =>
      expect(lastReq(list)).toEqual(
        expect.objectContaining({
          categories: [GtmStrategyCategory.COMMUNITY_EVENTS],
          businessModels: [GtmBusinessModel.SUBSCRIPTION, GtmBusinessModel.FREEMIUM],
          businessTypes: [GtmBusinessType.DEVELOPER_TOOLS],
          stage: "launch",
          effort: "low",
          cost: "free",
          query: "meetup",
          fitsMyBusiness: false,
        }),
      ),
    );
    // Every filter is on the URL, as on the other GTM pages.
    expect(router.state.location.search).toEqual(
      expect.objectContaining({
        view: "library",
        all: "1",
        cat: String(GtmStrategyCategory.COMMUNITY_EVENTS),
        model: `${GtmBusinessModel.SUBSCRIPTION},${GtmBusinessModel.FREEMIUM}`,
        type: String(GtmBusinessType.DEVELOPER_TOOLS),
        stage: "launch",
        effort: "low",
        cost: "free",
        q: "meetup",
      }),
    );
    fireEvent.click(within(lib).getByRole("button", { name: "Clear filters (8)" }));
    await waitFor(() => expect(lastReq(list)).toEqual(expect.objectContaining({ categories: [], businessModels: [], businessTypes: [], fitsMyBusiness: false })));
    expect(lastReq(list).query).toBeUndefined();
    expect(within(lib).getByPlaceholderText("Search the library")).toHaveValue("");
    expect(router.state.location.search).toEqual({ view: "library", all: "1" });
  });

  it("keeps the last answer and its count on screen while a filter change is read", async () => {
    let calls = 0;
    const list = vi.fn(() => (++calls === 1 ? { entries: [shipDaily, meetup] } : new Promise(() => {})));
    renderGtm(<StrategyView />, { ...reads, "GtmService.ListStrategyLibrary": list }, at("?view=library"));
    const lib = await screen.findByTestId("gtm-library");
    expect(await within(lib).findByText("2 entries")).toBeInTheDocument();
    fireEvent.click(within(lib).getByRole("button", { name: "Community & events" }));
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
    expect(within(lib).getByText("2 entries")).toBeInTheDocument();
    expect(within(lib).getByRole("heading", { name: "Ship something daily" })).toBeInTheDocument();
  });

  it("reads its filters from the URL, and leaving the library drops them", async () => {
    const list = vi.fn(() => ({ entries: [meetup] }));
    const { router } = renderGtm(
      <StrategyView />,
      { ...reads, "GtmService.ListStrategyLibrary": list },
      at(`?view=library&all=1&cat=${GtmStrategyCategory.COMMUNITY_EVENTS}&model=${GtmBusinessModel.FREE_OSS}&stage=growth&q=meetup`),
    );
    const lib = await screen.findByTestId("gtm-library");
    await within(lib).findByRole("heading", { name: "Host a local meetup" });
    expect(lastReq(list)).toEqual(
      expect.objectContaining({ fitsMyBusiness: false, categories: [GtmStrategyCategory.COMMUNITY_EVENTS], businessModels: [GtmBusinessModel.FREE_OSS], stage: "growth", query: "meetup" }),
    );
    expect(within(lib).getByRole("radio", { name: "Show all" })).toHaveAttribute("aria-checked", "true");
    expect(within(lib).getByRole("button", { name: "Community & events", pressed: true })).toBeInTheDocument();
    expect(within(lib).getByPlaceholderText("Search the library")).toHaveValue("meetup");
    expect(router.state.location.search).toEqual(expect.objectContaining({ view: "library", q: "meetup" }));
  });

  it("hints at Positioning when the business type and models are not set", async () => {
    renderGtm(
      <StrategyView />,
      { ...reads, "GtmService.GetPositioning": { response: { positioning: create(GtmPositioningSchema, { orgId: TEST_ORG, revision: 0 }) } } },
      at("?view=library"),
    );
    const hint = await screen.findByTestId("gtm-library-profile-hint");
    expect(within(hint).getByRole("link", { name: "Set your business type in Positioning to see what fits" })).toHaveAttribute("href", "/gtm/positioning");
    cleanup();
    renderGtm(<StrategyView />, reads, at("?view=library"));
    await screen.findByRole("heading", { name: "Ship something daily" });
    expect(screen.queryByTestId("gtm-library-profile-hint")).not.toBeInTheDocument();
  });

  it("labels an entry's facets and who it fits", async () => {
    expect(entryFacets(shipDaily)).toEqual(["Stage: Launch", "Effort: Medium", "Cost: Free"]);
    expect(entryFits(shipDaily)).toBe("Any business");
    expect(entryFits(meetup)).toBe("Developer tools · Free / open source");
    renderGtm(<StrategyView />, reads, at("?view=library"));
    const card = await screen.findByRole("article", { name: "Host a local meetup" });
    expect(within(card).getByText("Fits: Developer tools · Free / open source")).toBeInTheDocument();
  });

  it("opens an entry: why it works, the questions that tailor it, and its suggested workflow", async () => {
    const get = vi.fn(() => ({ entry: shipDaily }));
    const { router } = renderGtm(<StrategyView />, { ...reads, "GtmService.GetStrategyLibraryEntry": get }, at("?view=library"));
    fireEvent.click(await screen.findByRole("button", { name: "Details: Ship something daily" }));
    await waitFor(() => expect(router.state.location.search).toEqual(expect.objectContaining({ view: "library", entry: "sample-ship-daily" })));
    const detail = await screen.findByTestId("gtm-library-entry");
    expect(await within(detail).findByText("Five reasons to talk about you in one week.")).toBeInTheDocument();
    expect(within(detail).getByText("What five small things could ship this month?")).toBeInTheDocument();
    const workflow = within(detail).getByTestId("gtm-suggested-workflow");
    expect(within(workflow).getByText(/draft the day's post from the changelog/)).toBeInTheDocument();
    expect(within(workflow).getByRole("button", { name: "Create this workflow" })).toBeInTheDocument();
    expect(get).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, key: "sample-ship-daily" }));
  });

  it("says so when a linked entry is no longer in the library", async () => {
    renderGtm(
      <StrategyView />,
      { ...reads, "GtmService.GetStrategyLibraryEntry": { error: new ConnectError("no", Code.NotFound) } },
      at("?view=library&entry=sample-gone"),
    );
    expect(await screen.findByText('The library no longer has "sample-gone".')).toBeInTheDocument();
  });

  it("adds an entry as a strategy, with a first campaign, and opens it", async () => {
    const use = vi.fn(() => ({ strategy: { ...draft, id: "str-new" } }));
    const { router } = renderGtm(<StrategyView />, { ...reads, "GtmService.UseLibraryStrategy": use }, at("?view=library"));
    fireEvent.click(await screen.findByRole("button", { name: "Add as strategy: Ship something daily" }));
    const dialog = await screen.findByTestId("gtm-add-from-library");
    expect(within(dialog).getByLabelText("What five small things could ship this month?")).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("switch"));
    fireEvent.change(within(dialog).getByLabelText("Campaign name"), { target: { value: "Ship daily, March" } });
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Add as strategy" }));
    await waitFor(() => expect(use).toHaveBeenCalled());
    const req = (use.mock.calls[0] as unknown[])[0] as UseLibraryStrategyRequest;
    expect(req).toEqual(expect.objectContaining({ orgId: TEST_ORG, libraryKey: "sample-ship-daily", createFirstCampaign: true, campaignName: "Ship daily, March", tailorAnswers: [] }));
    await waitFor(() => expect(router.state.location.search).toEqual(expect.objectContaining({ strategy: "str-new" })));
  });

  it("adds an entry without a campaign by default", async () => {
    const use = vi.fn(() => ({ strategy: { ...draft, id: "str-new" } }));
    renderGtm(<StrategyView />, { ...reads, "GtmService.ListStrategies": { response: { strategies: [active] } }, "GtmService.UseLibraryStrategy": use }, at("?view=library"));
    fireEvent.click(await screen.findByRole("button", { name: "Add as strategy: Host a local meetup" }));
    await screen.findByTestId("gtm-add-from-library");
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Add as strategy" }));
    await waitFor(() => expect(use).toHaveBeenCalled());
    const req = (use.mock.calls[0] as unknown[])[0] as UseLibraryStrategyRequest;
    expect(req.createFirstCampaign).toBe(false);
    expect(req.campaignName).toBeUndefined();
  });

  it("never adds an entry twice: one the org already has a strategy from reads Added and opens it", async () => {
    const use = vi.fn();
    const { router } = renderGtm(<StrategyView />, { ...reads, "GtmService.UseLibraryStrategy": use }, at("?view=library"));
    // "Office hours" came from the meetup entry.
    const card = await screen.findByRole("article", { name: "Host a local meetup" });
    await waitFor(() => expect(within(card).getByRole("button", { name: "Added: Host a local meetup. Open the strategy" })).toBeInTheDocument());
    expect(within(card).queryByRole("button", { name: /^Add as strategy/ })).not.toBeInTheDocument();
    fireEvent.click(within(card).getByRole("button", { name: /^Added/ }));
    await waitFor(() => expect(router.state.location.search).toEqual(expect.objectContaining({ strategy: "str-2" })));
    expect(use).not.toHaveBeenCalled();
  });

  it("offers more when the service has another page, and keeps what it read when that fails", async () => {
    const page = vi.fn((req: unknown) => {
      if ((req as { pageToken: string }).pageToken === "") return { entries: [shipDaily], nextPageToken: "p2" };
      throw new ConnectError("down", Code.Unavailable);
    });
    renderGtm(<StrategyView />, { ...reads, "GtmService.ListStrategyLibrary": page }, at("?view=library"));
    expect(await screen.findByText("1+ entry")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show more" }));
    expect(await screen.findByTestId("gtm-library-partial")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Ship something daily" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(page).toHaveBeenCalledTimes(3));
  });
});
