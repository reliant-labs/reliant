// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Voice over GtmService (a mock transport): the style guides read,
 * created (revision 0), edited and cleared; a conflict that keeps the typed
 * text and shows what the guide reads now; the angles by what they wait for,
 * a person making an agent's draft active, and creating and editing one.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmChannelSchema, GtmChannelStatus, GtmClaimSchema, GtmClaimStatus } from "@/gen/reliant/v1/gtm_pb";
import {
  GtmAngleProofSchema,
  GtmAngleSchema,
  GtmAngleSource,
  GtmAngleStatus,
  GtmStyleGuideSchema,
  GtmStyleScope,
  type CreateAngleRequest,
  type GtmAngle,
  type GtmStyleGuide,
  type UpdateAngleRequest,
  type UpdateStyleGuideRequest,
} from "@/gen/reliant/v1/gtm_voice_pb";
import { toast } from "@/lib/toast-manager";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { angleKeyOf, linesOf, proofStatusOf } from "../voice";
import { VoiceView } from "../VoicePage";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn() } }));
vi.mock("../../Approvals/usePersonNames", () => ({ usePersonNames: () => (id: string) => ({ "user-ada": "Ada Lovelace" })[id] ?? id }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const LONG_POST = "GTM_ITEM_FORMAT_LONG_POST";
const guide = (scope: GtmStyleScope, scopeRef: string, guideMd: string, revision = 1) =>
  create(GtmStyleGuideSchema, { id: `g-${scope}-${scopeRef}`, orgId: TEST_ORG, scope, scopeRef, guideMd, revision, updatedBy: "user-ada" });
const voice = guide(GtmStyleScope.ORG, "", "Warm and plain.", 4);
const blog = guide(GtmStyleScope.FORMAT, LONG_POST, "Under 900 words.", 2);
const channel = (id: string, name: string, status = GtmChannelStatus.ACTIVE) => create(GtmChannelSchema, { id, orgId: TEST_ORG, key: id, name, status });

const active = create(GtmAngleSchema, {
  id: "a-1", orgId: TEST_ORG, key: "small-batch", name: "Small batch", audienceMd: "Home brewers.", keyPoints: ["Tasted first"], dos: ["Name the farm"], donts: ["No snobbery"],
  status: GtmAngleStatus.ACTIVE, source: GtmAngleSource.PERSON, revision: 3, updatedBy: "user-ada",
  proofs: [create(GtmAngleProofSchema, { claimId: "c-1", text: "Shipping is free", status: "GTM_CLAIM_STATUS_VERIFIED" })],
});
const agentDraft = create(GtmAngleSchema, {
  id: "a-2", orgId: TEST_ORG, key: "roast-date", name: "Roast date", keyPoints: ["Fresh"], status: GtmAngleStatus.DRAFT, source: GtmAngleSource.AGENT, revision: 5, updatedBy: "user-ada",
  proofs: [create(GtmAngleProofSchema, { claimId: "c-2", text: "Bags carry the date", status: "GTM_CLAIM_STATUS_UNVERIFIED" })],
});
const retired = create(GtmAngleSchema, { id: "a-3", orgId: TEST_ORG, key: "old", name: "Old news", status: GtmAngleStatus.ARCHIVED, source: GtmAngleSource.PERSON, revision: 1 });

/** The page's reads over mutable lists, so a write or someone else's change shows on the re-read. */
function world({ guides = [voice, blog], angles = [active, agentDraft, retired] }: { guides?: GtmStyleGuide[]; angles?: GtmAngle[] } = {}) {
  const w = { guides, angles };
  const handlers = {
    "GtmService.GetStyleGuides": () => ({ guides: w.guides }),
    "GtmService.ListAngles": () => ({ angles: w.angles }),
    "GtmService.ListChannels": { response: { channels: [channel("ch-li", "LinkedIn"), channel("ch-x", "X"), channel("ch-old", "Old forum", GtmChannelStatus.ARCHIVED)] } },
    "GtmService.ListClaims": {
      response: {
        claims: [
          create(GtmClaimSchema, { id: "c-1", text: "Shipping is free", status: GtmClaimStatus.VERIFIED }),
          create(GtmClaimSchema, { id: "c-9", text: "An old price", status: GtmClaimStatus.RETIRED }),
        ],
      },
    },
  };
  return { w, handlers };
}
const at = { path: "/gtm/voice" };
const conflict = () => new ConnectError("changed", Code.Aborted);
const requestOf = <T,>(fn: ReturnType<typeof vi.fn>, call = 0) => fn.mock.calls[call]![0] as T;

describe("the Voice page's conversions", () => {
  it("makes a key from a name, one the org does not hold", () => {
    expect(angleKeyOf("Fresh by the date!", [])).toBe("fresh-by-the-date");
    expect(angleKeyOf("Small batch", ["small-batch", "small-batch-2"])).toBe("small-batch-3");
    expect(angleKeyOf("新鮮", [])).toBe("angle");
    const long = angleKeyOf("x".repeat(200), ["x".repeat(64)]);
    expect(long).toMatch(/^x{60}-2$/);
  });

  it("reads lines, and a proof fact's status by its name", () => {
    expect(linesOf(" one \n\n two\n")).toEqual(["one", "two"]);
    expect(proofStatusOf("GTM_CLAIM_STATUS_VERIFIED")).toBe(GtmClaimStatus.VERIFIED);
    expect(proofStatusOf("GTM_CLAIM_STATUS_FROM_THE_FUTURE")).toBe(GtmClaimStatus.UNSPECIFIED);
  });
});

describe("style guides", () => {
  it("shows your voice and the guides written, with who edited them", async () => {
    renderGtm(<VoiceView />, world().handlers, at);
    const org = await screen.findByTestId("gtm-voice-org");
    expect(within(org).getByText("Warm and plain.")).toBeInTheDocument();
    expect(within(org).getByText(/Last edited by Ada Lovelace/)).toBeInTheDocument();
    const byType = screen.getByRole("group", { name: "By type of writing" });
    expect(within(byType).getByText("Under 900 words.")).toBeInTheDocument();
    // Long post has one, so it is not offered again; an archived channel is not offered at all.
    expect(within(byType).queryByRole("option", { name: /Long post/ })).toBeNull();
    const byChannel = screen.getByRole("group", { name: "By channel" });
    await waitFor(() => expect(within(byChannel).getAllByRole("option").map((o) => o.textContent)).toEqual(["Choose a channel", "LinkedIn", "X"]));
  });

  it("says what to write when there is no voice yet, and the first save creates it", async () => {
    const { w, handlers } = world({ guides: [] });
    const update = vi.fn(() => {
      w.guides = [guide(GtmStyleScope.ORG, "", "Friendly.")];
      return { guide: w.guides[0], created: true };
    });
    renderGtm(<VoiceView />, { ...handlers, "GtmService.UpdateStyleGuide": update }, at);
    expect(await screen.findByText(/the tone, words to use or avoid, and a line or two you like/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Write your voice" }));
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Your voice"), { target: { value: "Friendly." } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByLabelText("Your voice")).toBeNull());
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, scope: GtmStyleScope.ORG, scopeRef: "", expectedRevision: 0, guideMd: "Friendly." }));
    expect(screen.getByText("Friendly.")).toBeInTheDocument();
  });

  it("adds a guide for a channel that has none, and keeps it listed once saved", async () => {
    const { w, handlers } = world();
    const update = vi.fn(() => {
      const added = guide(GtmStyleScope.CHANNEL, "ch-li", "No hashtags.");
      w.guides = [...w.guides, added];
      return { guide: added, created: true };
    });
    renderGtm(<VoiceView />, { ...handlers, "GtmService.UpdateStyleGuide": update }, at);
    const byChannel = await screen.findByRole("group", { name: "By channel" });
    await within(byChannel).findByRole("option", { name: "LinkedIn" });
    fireEvent.change(within(byChannel).getByLabelText("Channel"), { target: { value: "ch-li" } });
    fireEvent.click(within(byChannel).getByRole("button", { name: "Add guide: By channel" }));
    fireEvent.change(within(byChannel).getByLabelText("LinkedIn"), { target: { value: "No hashtags." } });
    fireEvent.click(within(byChannel).getByRole("button", { name: "Save" }));
    expect(await within(byChannel).findByRole("button", { name: "Edit: LinkedIn" })).toBeInTheDocument();
    expect(within(byChannel).getByText("No hashtags.")).toBeInTheDocument();
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ scope: GtmStyleScope.CHANNEL, scopeRef: "ch-li", expectedRevision: 0 }));
  });

  it("names a type of writing by its format when it adds one", async () => {
    const update = vi.fn(() => ({ guide: guide(GtmStyleScope.FORMAT, "GTM_ITEM_FORMAT_SHORT_POST", "Short.") }));
    renderGtm(<VoiceView />, { ...world().handlers, "GtmService.UpdateStyleGuide": update }, at);
    const byType = await screen.findByRole("group", { name: "By type of writing" });
    const option = within(byType).getByRole("option", { name: /^Short post/ }) as HTMLOptionElement;
    fireEvent.change(within(byType).getByLabelText("Type of writing"), { target: { value: option.value } });
    fireEvent.click(within(byType).getByRole("button", { name: /^Add guide/ }));
    fireEvent.change(within(byType).getByLabelText("Short post"), { target: { value: "Short." } });
    fireEvent.click(within(byType).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ scope: GtmStyleScope.FORMAT, scopeRef: "GTM_ITEM_FORMAT_SHORT_POST" })));
  });

  it("keeps the typed text on a conflict, shows what the guide reads now, and saves over it when asked again", async () => {
    const { w, handlers } = world();
    const update = vi.fn((req: unknown) => {
      if ((req as UpdateStyleGuideRequest).expectedRevision !== w.guides[0]!.revision) throw conflict();
      return { guide: guide(GtmStyleScope.ORG, "", (req as UpdateStyleGuideRequest).guideMd, 6) };
    });
    renderGtm(<VoiceView />, { ...handlers, "GtmService.UpdateStyleGuide": update }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Edit: Your voice" }));
    fireEvent.change(screen.getByLabelText("Your voice"), { target: { value: "Warm, plain and brief." } });
    w.guides = [guide(GtmStyleScope.ORG, "", "Formal, always.", 5), blog];
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    const moved = await screen.findByTestId("gtm-guide-moved");
    expect(within(moved).getByText("Formal, always.")).toBeInTheDocument();
    expect(screen.getByLabelText("Your voice")).toHaveValue("Warm, plain and brief.");
    expect(toast.warning).toHaveBeenCalledWith(expect.stringContaining("Your text is kept"));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    expect(requestOf<UpdateStyleGuideRequest>(update, 1)).toMatchObject({ expectedRevision: 5, guideMd: "Warm, plain and brief." });
  });

  it("keeps an open guide's text when someone else cleared it meanwhile", async () => {
    const { w, handlers } = world();
    const update = vi.fn(() => {
      throw conflict();
    });
    renderGtm(<VoiceView />, { ...handlers, "GtmService.UpdateStyleGuide": update }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Edit: Long post" }));
    fireEvent.change(screen.getByLabelText("Long post"), { target: { value: "Under 700 words." } });
    w.guides = [voice, guide(GtmStyleScope.FORMAT, LONG_POST, "", 3)];
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(within(await screen.findByTestId("gtm-guide-moved")).getByText("(empty)")).toBeInTheDocument();
    expect(screen.getByLabelText("Long post")).toHaveValue("Under 700 words.");
  });

  it.each([
    { name: "Small batch", angles: [active], cleared: [guide(GtmStyleScope.ANGLE, active.id, "", 3)] },
    { name: "An angle", angles: [], cleared: [] },
  ])("keeps the sole angle guide's editor on a clear conflict ($name)", async ({ name, angles, cleared }) => {
    const { w, handlers } = world({ guides: [guide(GtmStyleScope.ANGLE, active.id, "Name the farm.", 2)], angles });
    const update = vi.fn(() => {
      throw conflict();
    });
    renderGtm(<VoiceView />, { ...handlers, "GtmService.UpdateStyleGuide": update }, at);
    const group = await screen.findByRole("group", { name: "By messaging angle" });
    fireEvent.click(within(group).getByRole("button", { name: `Edit: ${name}` }));
    fireEvent.change(within(group).getByLabelText(name), { target: { value: "Name the farm and farmer." } });
    w.guides = cleared;
    fireEvent.click(within(group).getByRole("button", { name: "Save" }));
    expect(within(await screen.findByTestId("gtm-guide-moved")).getByText("(empty)")).toBeInTheDocument();
    expect(within(group).getByLabelText(name)).toHaveValue("Name the farm and farmer.");
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ scope: GtmStyleScope.ANGLE, scopeRef: active.id, expectedRevision: 2 }));
    fireEvent.click(within(group).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("group", { name: "By messaging angle" })).toBeNull();
  });

  it("clears a guide once confirmed, and refuses one that is too long", async () => {
    const update = vi.fn(() => ({ guide: guide(GtmStyleScope.FORMAT, LONG_POST, "", 3) }));
    renderGtm(<VoiceView />, { ...world().handlers, "GtmService.UpdateStyleGuide": update }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Edit: Your voice" }));
    fireEvent.change(screen.getByLabelText("Your voice"), { target: { value: "x".repeat(20001) } });
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.click(screen.getByRole("button", { name: "Clear: Long post" }));
    expect(update).not.toHaveBeenCalled();
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Clear guide" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ scopeRef: LONG_POST, expectedRevision: 2, guideMd: "" })));
  });

  it("says so when the guides can't be read", async () => {
    renderGtm(<VoiceView />, { ...world().handlers, "GtmService.GetStyleGuides": { error: new ConnectError("down", Code.Unavailable) } }, at);
    expect(await screen.findByText("Couldn't load your style guides")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Write your voice" })).toBeNull();
  });
});

describe("messaging angles", () => {
  it("lists what waits for a person first, then active, with archived ones on request", async () => {
    renderGtm(<VoiceView />, world().handlers, at);
    const waiting = await screen.findByRole("group", { name: "Waiting for you" });
    const draft = within(waiting).getByRole("article", { name: "Roast date" });
    expect(within(draft).getByText("Drafted by agent")).toBeInTheDocument();
    expect(within(draft).getByText("Not verified")).toBeInTheDocument();
    const card = within(screen.getByRole("group", { name: "Active" })).getByRole("article", { name: "Small batch" });
    for (const text of ["Drafted by a person", "Home brewers.", "Tasted first", "Name the farm", "No snobbery", "Shipping is free", "Verified"]) expect(within(card).getByText(text)).toBeInTheDocument();
    expect(screen.queryByText("Old news")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Show archived (1)" }));
    expect(screen.getByText("Old news")).toBeInTheDocument();
  });

  it("makes an agent's draft active, at the revision on screen", async () => {
    const { w, handlers } = world();
    const update = vi.fn(() => {
      const next = create(GtmAngleSchema, { ...agentDraft, status: GtmAngleStatus.ACTIVE, revision: 6 });
      w.angles = [active, next];
      return { angle: next };
    });
    renderGtm(<VoiceView />, { ...handlers, "GtmService.UpdateAngle": update }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Make active: Roast date" }));
    await waitFor(() => expect(screen.queryByRole("group", { name: "Waiting for you" })).toBeNull());
    const req = requestOf<UpdateAngleRequest>(update);
    expect(req).toMatchObject({ id: "a-2", expectedRevision: 5, status: GtmAngleStatus.ACTIVE });
    // Only the status: nothing the person did not change is sent.
    expect([req.name, req.keyPoints, req.claimIds]).toEqual([undefined, undefined, undefined]);
  });

  it("archives an angle once confirmed", async () => {
    const update = vi.fn(() => ({ angle: active }));
    renderGtm(<VoiceView />, { ...world().handlers, "GtmService.UpdateAngle": update }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Archive: Small batch" }));
    expect(update).not.toHaveBeenCalled();
    fireEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Archive" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ id: "a-1", expectedRevision: 3, status: GtmAngleStatus.ARCHIVED })));
  });

  it("creates an angle, active or as a draft, with a key made from its name", async () => {
    const createAngle = vi.fn(() => ({ angle: active }));
    renderGtm(<VoiceView />, { ...world().handlers, "GtmService.CreateAngle": createAngle }, at);
    await screen.findByRole("article", { name: "Small batch" });
    fireEvent.click(screen.getByRole("button", { name: "New angle" }));
    const form = await screen.findByTestId("gtm-angle-form");
    expect(screen.getByRole("button", { name: "Save and make active" })).toBeDisabled();
    fireEvent.change(within(form).getByLabelText("Name"), { target: { value: "Small batch" } });
    fireEvent.change(within(form).getByLabelText("Key points"), { target: { value: "One\n\n Two " } });
    fireEvent.change(within(form).getByLabelText("Don't"), { target: { value: "Never shout" } });
    fireEvent.click(within(form).getByLabelText("Proof facts"));
    expect(screen.queryByRole("option", { name: /An old price/ })).toBeNull();
    fireEvent.click(await screen.findByRole("option", { name: /Shipping is free/ }));
    fireEvent.click(screen.getByRole("button", { name: "Save and make active" }));
    await waitFor(() => expect(screen.queryByTestId("gtm-angle-form")).toBeNull());
    expect(requestOf<CreateAngleRequest>(createAngle)).toMatchObject({
      key: "small-batch-2", name: "Small batch", keyPoints: ["One", "Two"], dos: [], donts: ["Never shout"], claimIds: ["c-1"], status: GtmAngleStatus.ACTIVE,
    });
  });

  it("keeps the form when the name was just taken", async () => {
    const createAngle = vi.fn(() => {
      throw new ConnectError("exists", Code.AlreadyExists);
    });
    renderGtm(<VoiceView />, { ...world().handlers, "GtmService.CreateAngle": createAngle }, at);
    await screen.findByRole("article", { name: "Small batch" });
    fireEvent.click(screen.getByRole("button", { name: "New angle" }));
    fireEvent.change(await screen.findByLabelText("Name"), { target: { value: "Gifts" } });
    fireEvent.click(screen.getByRole("button", { name: "Save as draft" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Someone just added an angle with this name");
    expect(screen.getByLabelText("Name")).toHaveValue("Gifts");
  });

  it("edits only what changed, and keeps the typed text and the other person's fields on a conflict", async () => {
    const { w, handlers } = world();
    const update = vi.fn((req: unknown) => {
      if ((req as UpdateAngleRequest).expectedRevision !== w.angles[0]!.revision) throw conflict();
      return { angle: w.angles[0] };
    });
    renderGtm(<VoiceView />, { ...handlers, "GtmService.UpdateAngle": update }, at);
    fireEvent.click(await screen.findByRole("button", { name: "Edit: Small batch" }));
    fireEvent.change(await screen.findByLabelText("Key points"), { target: { value: "Tasted twice" } });
    w.angles = [create(GtmAngleSchema, { ...active, keyPoints: ["Tasted by Bob"], audienceMd: "Offices.", revision: 4 }), agentDraft];
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    const moved = await screen.findByTestId("gtm-angle-moved");
    expect(moved).toHaveTextContent("Key points now: Tasted by Bob");
    expect(moved).not.toHaveTextContent("Audience now");
    expect(screen.getByLabelText("Key points")).toHaveValue("Tasted twice");
    expect(screen.getByLabelText("Audience")).toHaveValue("Offices.");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    const req = requestOf<UpdateAngleRequest>(update, 1);
    expect(req).toMatchObject({ expectedRevision: 4, keyPoints: { values: ["Tasted twice"] } });
    expect([req.name, req.audienceMd, req.dos, req.donts, req.claimIds, req.status]).toEqual(Array(6).fill(undefined));
  });
});
