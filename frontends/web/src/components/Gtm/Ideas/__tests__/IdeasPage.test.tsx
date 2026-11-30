// Copyright (c) 2026 Reliant Labs

/**
 * GTM › My ideas over GtmService (a mock transport): the list reads the org's
 * ideas, the status tabs filter them, and "Ask the agent for ideas" opens a
 * chat with the prompt waiting, unsent, and creates no workflow. With no ideas
 * yet the page starts from the idea bank; adding an entry is a person's click. One idea's
 * page: Accept and Reject are SetIdeaStatus on the revision on screen, and a
 * draft edit writes the body back whole.
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, getDefaultNormalizer, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmEvidenceSchema, GtmIdeaKind, GtmIdeaSchema, GtmIdeaSource, GtmIdeaStatus, GtmStrategyLibraryEntrySchema, GtmTailorAnswerSchema } from "@/gen/reliant/v1/gtm_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { AskAgentModeProvider } from "../../../Forge/Observability/AskReliant/askAgentMode";
import { IdeaDetailView, tailorQuestionsOf } from "../IdeaDetailPage";
import { ASK_FOR_IDEAS_PROMPT, PROMPT_COPIED, PROMPT_COPY_FAILED } from "../AskForIdeas";
import { BANK_STRIP_SIZE } from "../IdeaBankStrip";
import { joinIdeaBody, splitIdeaBody } from "../ideaBody";
import { IdeasView } from "../IdeasPage";

const started = vi.hoisted(() => ({ calls: [] as unknown[] }));
vi.mock("../../../Forge/Observability/AskReliant/startAskReliantChat", () => ({
  startAskReliantChat: async (args: unknown) => {
    started.calls.push(args);
    return { worktreeId: "wt-1" };
  },
}));
vi.mock("@/store/projectStore", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/store/projectStore")>();
  return { ...actual, useProjectStore: Object.assign(() => null, { getState: () => ({ currentProject: { id: "p1", name: "site" } }) }) };
});
vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), success: vi.fn() } }));

afterEach(() => {
  cleanup();
  started.calls = [];
});

const proposed = create(GtmIdeaSchema, {
  id: "idea-1",
  orgId: TEST_ORG,
  kind: GtmIdeaKind.CONTENT,
  title: "Explain flows in one post",
  bodyMd: "Docs views are high but few create a flow.\n\n# The post\n\nBuild one in five minutes.",
  status: GtmIdeaStatus.PROPOSED,
  source: GtmIdeaSource.AGENT,
  revision: 2,
});
const accepted = create(GtmIdeaSchema, { ...proposed, id: "idea-2", title: "Launch post", status: GtmIdeaStatus.ACCEPTED, source: GtmIdeaSource.HUMAN });

const bankEntries = Array.from({ length: BANK_STRIP_SIZE }, (_, i) =>
  create(GtmStrategyLibraryEntrySchema, { key: `play-${i + 1}`, name: `Play ${i + 1}`, summaryMd: `Why play ${i + 1} works.\nMore detail.`, suggestedWorkflowMd: `Run play ${i + 1} weekly.` }),
);

const lists = {
  "GtmService.ListCampaigns": { response: { campaigns: [] } },
  "GtmService.ListItems": { response: { items: [] } },
  "GtmService.ListChannels": { response: { channels: [] } },
};

describe("ideaBody", () => {
  it("reads the first paragraph as why and the rest as the draft, and joins them back", () => {
    const body = splitIdeaBody(proposed.bodyMd);
    expect(body.why).toBe("Docs views are high but few create a flow.");
    expect(body.draft).toBe("# The post\n\nBuild one in five minutes.");
    expect(joinIdeaBody(body)).toBe(proposed.bodyMd);
    expect(splitIdeaBody("Only a reason.")).toEqual({ why: "Only a reason.", draft: "" });
  });

  it.each([
    "  Reason with spaces.  \n\n  Draft with spaces.  ",
    "\nReason.\n\n\nDraft.\n\n",
    "\n\nDraft without a reason.\n",
    "\n\nWhy line.\n\nDraft.",
    "\n \n\nOnly a reason, after blank lines.\n",
    "Reason.\n\n    code  \n\n    more code\n\n",
    "  Only a reason.  \n",
    "Reason.\n\n",
    "\n\n",
    " \t ",
    "",
  ])("round-trips authored whitespace in %j", (source) => {
    expect(joinIdeaBody(splitIdeaBody(source))).toBe(source);
  });

  it("looks for the separator after leading blank lines, and keeps them in why", () => {
    const body = splitIdeaBody("\n\nWhy line.\n\nDraft.");
    expect(body).toEqual({ why: "\n\nWhy line.", draft: "Draft." });
    expect(body.why.trim()).toBe("Why line.");
    // Leading blank lines and no separator after them: all of it is why (it
    // was all draft while the leading blank lines counted as the separator).
    expect(splitIdeaBody("\n\nDraft without a reason.\n")).toEqual({ why: "\n\nDraft without a reason.\n", draft: "" });
    expect(splitIdeaBody("\r\n \t\r\nWhy.\r\n\r\nDraft.")).toEqual({ why: "\r\n \t\r\nWhy.", draft: "Draft." });
  });

  it("normalizes only the first blank-line separator", () => {
    const body = splitIdeaBody("  Reason.\r\n \t\r\n\r\n  Draft.  \r\n\r\n");
    expect(body).toEqual({ why: "  Reason.", draft: "\r\n  Draft.  \r\n\r\n" });
    expect(joinIdeaBody(body)).toBe("  Reason.\n\n\r\n  Draft.  \r\n\r\n");
    expect(joinIdeaBody({ why: body.why, draft: "\n  Edited draft.  \n\n" })).toBe("  Reason.\n\n\n  Edited draft.  \n\n");
  });
});

describe("IdeasView", () => {
  it("lists the org's ideas, and a status tab filters them", async () => {
    const list = vi.fn(() => ({ ideas: [proposed, accepted] }));
    renderGtm(<IdeasView />, { ...lists, "GtmService.ListIdeas": list }, { path: "/gtm/ideas?status=proposed", routePath: "/gtm/ideas" });
    expect(await screen.findByText("Explain flows in one post")).toBeInTheDocument();
    expect(screen.queryByText("Launch post")).not.toBeInTheDocument();
    expect(screen.getByText("Docs views are high but few create a flow.")).toBeInTheDocument();
    expect(list).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG }));
    expect(screen.queryByTestId("gtm-ideas-truncated")).not.toBeInTheDocument();
  });

  it("says when it shows only the first page", async () => {
    renderGtm(<IdeasView />, { ...lists, "GtmService.ListIdeas": { response: { ideas: [proposed], nextPageToken: "next" } } }, { path: "/gtm/ideas" });
    expect(await screen.findByTestId("gtm-ideas-truncated")).toHaveTextContent("Showing the first 200 ideas.");
  });

  it("asks the agent in a new chat, the prompt waiting unsent", async () => {
    renderGtm(<IdeasView />, { ...lists, "GtmService.ListIdeas": { response: { ideas: [] } } }, { path: "/gtm/ideas" });
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent for ideas" }));
    expect(screen.getByLabelText("Prompt")).toHaveValue(ASK_FOR_IDEAS_PROMPT);
    fireEvent.click(screen.getByRole("button", { name: "Open chat" }));
    await waitFor(() => expect(started.calls).toHaveLength(1));
    expect(started.calls[0]).toEqual(expect.objectContaining({ prompt: ASK_FOR_IDEAS_PROMPT, send: false, project: expect.objectContaining({ id: "p1" }) }));
    expect(ASK_FOR_IDEAS_PROMPT).toContain("list_gtm_strategy_library with diverse=true");
    expect(ASK_FOR_IDEAS_PROMPT).toContain("library_key");
  });

  it("starts with no ideas: a line, Ask the agent, and a spread of the idea bank", async () => {
    const bank = vi.fn(() => ({ entries: bankEntries }));
    renderGtm(<IdeasView />, { ...lists, "GtmService.ListIdeas": { response: { ideas: [] } }, "GtmService.ListStrategyLibrary": bank }, { path: "/gtm/ideas" });
    const first = await screen.findByTestId("gtm-ideas-first-run");
    expect(first).toHaveTextContent("Your ideas will appear here. Start from the idea bank.");
    expect(within(first).getByRole("button", { name: "Ask the agent for ideas" })).toBeInTheDocument();
    expect(await within(first).findAllByTestId("gtm-idea-bank-card")).toHaveLength(BANK_STRIP_SIZE);
    expect(bank).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, diverse: true, fitsMyBusiness: true, pageSize: BANK_STRIP_SIZE }));
    expect(within(first).getByRole("link", { name: "Browse the whole idea bank" })).toHaveAttribute("href", "/gtm/strategy?view=library");
    expect(screen.getByRole("heading", { name: "My ideas" })).toBeInTheDocument();
  });

  it("adds a bank entry to my ideas on a click, and opens it", async () => {
    const createIdea = vi.fn(() => ({ idea: create(GtmIdeaSchema, { id: "idea-new", orgId: TEST_ORG, title: "Play 3", revision: 1 }) }));
    const { router } = renderGtm(
      <IdeasView />,
      { ...lists, "GtmService.ListIdeas": { response: { ideas: [] } }, "GtmService.ListStrategyLibrary": { response: { entries: bankEntries } }, "GtmService.CreateIdea": createIdea },
      { path: "/gtm/ideas" },
    );
    fireEvent.click(await screen.findByRole("button", { name: "Add to my ideas: Play 3" }));
    await waitFor(() => expect(createIdea).toHaveBeenCalled());
    expect(createIdea).toHaveBeenCalledWith(
      expect.objectContaining({ orgId: TEST_ORG, kind: GtmIdeaKind.GTM, title: "Play 3", bodyMd: "Why play 3 works.\nMore detail.", libraryKey: "play-3", suggestedWorkflowMd: "Run play 3 weekly." }),
    );
    await waitFor(() => expect(router.state.location.pathname).toBe("/gtm/ideas/idea-new"));
  });

  it("offers the idea bank beside the list once there are ideas", async () => {
    renderGtm(
      <IdeasView />,
      { ...lists, "GtmService.ListIdeas": { response: { ideas: [proposed] } }, "GtmService.ListStrategyLibrary": { response: { entries: bankEntries } } },
      { path: "/gtm/ideas" },
    );
    await screen.findByText("Explain flows in one post");
    expect(screen.queryByTestId("gtm-ideas-first-run")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Add from the idea bank" }));
    expect(await screen.findAllByTestId("gtm-idea-bank-card")).toHaveLength(BANK_STRIP_SIZE);
  });

  it("where no chat can start, copies the prompt, and selects it when the clipboard refuses", async () => {
    const { toast } = await import("@/lib/toast-manager");
    const writeText = vi.fn((_text: string): Promise<void> => Promise.reject(new Error("denied")));
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    renderGtm(
      <AskAgentModeProvider mode="handoff">
        <IdeasView />
      </AskAgentModeProvider>,
      { ...lists, "GtmService.ListIdeas": { response: { ideas: [] } }, "GtmService.ListStrategyLibrary": { response: { entries: [] } } },
      { path: "/gtm/ideas" },
    );
    fireEvent.click(await screen.findByRole("button", { name: "Ask the agent for ideas" }));
    fireEvent.click(screen.getByRole("button", { name: "Copy prompt" }));
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith(PROMPT_COPY_FAILED));
    expect(writeText).toHaveBeenCalledWith(ASK_FOR_IDEAS_PROMPT);
    expect(screen.getByLabelText("Prompt")).toHaveFocus();
    expect(started.calls).toHaveLength(0);
    writeText.mockImplementation(() => Promise.resolve());
    fireEvent.click(screen.getByRole("button", { name: "Copy prompt" }));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith(PROMPT_COPIED));
  });
});

describe("IdeaDetailView", () => {
  const at = { path: "/gtm/ideas/idea-1", routePath: "/gtm/ideas/$ideaId" };

  it("accepts on the revision on screen", async () => {
    const setStatus = vi.fn(() => ({ idea: { ...proposed, status: GtmIdeaStatus.ACCEPTED, revision: 3 } }));
    renderGtm(<IdeaDetailView />, { ...lists, "GtmService.GetIdea": { response: { idea: proposed } }, "GtmService.SetIdeaStatus": setStatus }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Accept" }));
    await waitFor(() => expect(setStatus).toHaveBeenCalled());
    expect(setStatus).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "idea-1", expectedRevision: 2, status: GtmIdeaStatus.ACCEPTED }));
  });

  it("shows why without its leading blank lines", async () => {
    const padded = create(GtmIdeaSchema, { ...proposed, bodyMd: "\n\nWhy line.\n\nDraft." });
    renderGtm(<IdeaDetailView />, { ...lists, "GtmService.GetIdea": { response: { idea: padded } } }, at);
    // Untrimmed matching: the card's text is exactly the line, no blank lines before it.
    expect(await screen.findByText("Why line.", { normalizer: getDefaultNormalizer({ trim: false, collapseWhitespace: false }) })).toBeInTheDocument();
  });

  it("rejects after a confirm", async () => {
    const setStatus = vi.fn(() => ({ idea: { ...proposed, status: GtmIdeaStatus.REJECTED } }));
    renderGtm(<IdeaDetailView />, { ...lists, "GtmService.GetIdea": { response: { idea: proposed } }, "GtmService.SetIdeaStatus": setStatus }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Reject" }));
    const confirm = await screen.findAllByRole("button", { name: "Reject" });
    fireEvent.click(confirm[confirm.length - 1]!);
    await waitFor(() => expect(setStatus).toHaveBeenCalledWith(expect.objectContaining({ status: GtmIdeaStatus.REJECTED, expectedRevision: 2 })));
  });

  it("saves a draft edit with the rationale kept", async () => {
    const update = vi.fn(() => ({ idea: proposed }));
    renderGtm(<IdeaDetailView />, { ...lists, "GtmService.GetIdea": { response: { idea: proposed } }, "GtmService.UpdateIdea": update }, at);
    expect(await screen.findByText("Docs views are high but few create a flow.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Draft"), { target: { value: "A new draft." } });
    fireEvent.click(screen.getByRole("button", { name: "Save draft" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({ orgId: TEST_ORG, id: "idea-1", expectedRevision: 2, bodyMd: "Docs views are high but few create a flow.\n\nA new draft." }),
    );
  });

  it("marks an accepted idea done", async () => {
    const setStatus = vi.fn(() => ({ idea: { ...accepted, status: GtmIdeaStatus.DONE } }));
    renderGtm(<IdeaDetailView />, { ...lists, "GtmService.GetIdea": { response: { idea: accepted } }, "GtmService.SetIdeaStatus": setStatus }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Mark done" }));
    await waitFor(() => expect(setStatus).toHaveBeenCalledWith(expect.objectContaining({ id: "idea-2", expectedRevision: 2, status: GtmIdeaStatus.DONE })));
  });

  it("shows evidence's markdown as text with emphasis, never raw markers or markup, and links only http(s)", async () => {
    const withEvidence = create(GtmIdeaSchema, {
      ...proposed,
      evidence: [
        create(GtmEvidenceSchema, { title: "Signups (sample)", summaryMd: "**1 in 5** came from _search_ <img src=x>", url: "https://analytics.example/r/1" }),
        create(GtmEvidenceSchema, { title: "A note", summaryMd: "unpaired ** stays", url: "javascript:alert(1)" }),
      ],
    });
    renderGtm(<IdeaDetailView />, { ...lists, "GtmService.GetIdea": { response: { idea: withEvidence } } }, at);
    const bold = await screen.findByText("1 in 5");
    expect(bold.tagName).toBe("STRONG");
    expect(screen.getByText("search").tagName).toBe("EM");
    expect(screen.queryByText(/\*\*1 in 5/)).not.toBeInTheDocument();
    expect(document.querySelector("img[src='x']")).toBeNull();
    expect(screen.getByText(/came from/).textContent).toContain("<img src=x>");
    expect(screen.getByText("unpaired ** stays")).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Signups (sample)" });
    expect(link).toHaveAttribute("href", "https://analytics.example/r/1");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(screen.queryByRole("link", { name: "A note" })).not.toBeInTheDocument();
  });

  it("says when the items it looked through were only the newest page", async () => {
    renderGtm(
      <IdeaDetailView />,
      { ...lists, "GtmService.ListItems": { response: { items: [], nextPageToken: "more" } }, "GtmService.GetIdea": { response: { idea: accepted } } },
      at,
    );
    expect(await screen.findByTestId("gtm-idea-items-truncated")).toHaveTextContent("newest 500");
  });

  it("shows the library entry it started from, the tailor answers, and the suggested workflow", async () => {
    const fromBank = create(GtmIdeaSchema, {
      ...accepted,
      libraryKey: "sample-local-meetup",
      tailorAnswers: [create(GtmTailorAnswerSchema, { question: "Where do your users gather?", answer: "Two coworking spaces downtown." })],
      suggestedWorkflowMd: "Each month, draft the meetup invitation for a person to approve.",
    });
    const entry = create(GtmStrategyLibraryEntrySchema, { key: "sample-local-meetup", name: "Host a local meetup" });
    renderGtm(
      <IdeaDetailView />,
      { ...lists, "GtmService.GetIdea": { response: { idea: fromBank } }, "GtmService.GetStrategyLibraryEntry": { response: { entry } } },
      at,
    );
    const card = await screen.findByTestId("gtm-idea-library");
    const link = await within(card).findByRole("link", { name: "Host a local meetup" });
    expect(link).toHaveAttribute("href", "/gtm/strategy?view=library&entry=sample-local-meetup");
    expect(within(card).getByLabelText("Where do your users gather?")).toHaveValue("Two coworking spaces downtown.");
    expect(within(within(card).getByTestId("gtm-suggested-workflow")).getByRole("button", { name: "Create this workflow" })).toBeInTheDocument();
  });

  it("asks every tailor question the entry has, and saves a person's answers on the revision on screen", async () => {
    const fromBank = create(GtmIdeaSchema, {
      ...proposed,
      libraryKey: "sample-local-meetup",
      tailorAnswers: [create(GtmTailorAnswerSchema, { question: "Where do your users gather?", answer: "Two coworking spaces." })],
    });
    const entry = create(GtmStrategyLibraryEntrySchema, { key: "sample-local-meetup", name: "Host a local meetup", tailorQuestions: ["Where do your users gather?", "Who would speak?"] });
    const update = vi.fn(() => ({ idea: fromBank }));
    renderGtm(
      <IdeaDetailView />,
      { ...lists, "GtmService.GetIdea": { response: { idea: fromBank } }, "GtmService.GetStrategyLibraryEntry": { response: { entry } }, "GtmService.UpdateIdea": update },
      at,
    );
    const tailor = await screen.findByTestId("gtm-idea-tailor");
    const speak = await within(tailor).findByLabelText("Who would speak?");
    expect(speak).toHaveValue("");
    const save = within(tailor).getByRole("button", { name: "Save answers" });
    expect(save).toBeDisabled();
    fireEvent.change(speak, { target: { value: "  Our founder.  " } });
    fireEvent.click(save);
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({
        orgId: TEST_ORG,
        id: "idea-1",
        expectedRevision: 2,
        tailorAnswers: expect.objectContaining({
          answers: [
            expect.objectContaining({ question: "Where do your users gather?", answer: "Two coworking spaces." }),
            expect.objectContaining({ question: "Who would speak?", answer: "Our founder." }),
          ],
        }),
      }),
    );
  });

  it("orders tailor questions as the entry asks them, then answered ones it no longer asks", () => {
    expect(tailorQuestionsOf(["a", "b"], [{ question: "c" }, { question: "a" }])).toEqual(["a", "b", "c"]);
  });

  it("shows the raw key when the library no longer has the entry", async () => {
    const { ConnectError, Code } = await import("@connectrpc/connect");
    const gone = create(GtmIdeaSchema, { ...accepted, libraryKey: "sample-retired-play" });
    renderGtm(
      <IdeaDetailView />,
      { ...lists, "GtmService.GetIdea": { response: { idea: gone } }, "GtmService.GetStrategyLibraryEntry": { error: new ConnectError("no", Code.NotFound) } },
      at,
    );
    const entry = await screen.findByTestId("gtm-idea-library-entry");
    expect(await within(entry).findByText("sample-retired-play")).toBeInTheDocument();
    expect(within(entry).getByText("(no longer in the library)")).toBeInTheDocument();
    expect(within(entry).queryByRole("link")).not.toBeInTheDocument();
  });

  it("shows no library card for an idea that did not come from it", async () => {
    renderGtm(<IdeaDetailView />, { ...lists, "GtmService.GetIdea": { response: { idea: accepted } } }, at);
    await screen.findByRole("button", { name: "Mark done" });
    expect(screen.queryByTestId("gtm-idea-library")).not.toBeInTheDocument();
  });

  it("says when the idea is not there", async () => {
    const { ConnectError, Code } = await import("@connectrpc/connect");
    renderGtm(<IdeaDetailView />, { ...lists, "GtmService.GetIdea": { error: new ConnectError("no", Code.NotFound) } }, at);
    expect(await screen.findByText("Idea not found")).toBeInTheDocument();
  });
});
