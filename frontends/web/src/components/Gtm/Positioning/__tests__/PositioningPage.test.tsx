// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Positioning & facts over GtmService (a mock transport): the
 * positioning and its audiences, an edit on the revision on screen (0 when
 * there is none yet), and Verify, a person's act that records the source it
 * was checked against.
 */

import { create } from "@bufbuild/protobuf";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import {
  GtmBusinessModel,
  GtmBusinessType,
  GtmClaimCategory,
  GtmClaimSchema,
  GtmClaimSourceKind,
  GtmClaimStatus,
  GtmFirstPartySourcesSchema,
  GtmPositioningRevisionSchema,
  GtmPositioningSchema,
  GtmVerificationMethod,
  type UpdateFirstPartySourcesRequest,
  type UpdatePositioningRequest,
} from "@/gen/reliant/v1/gtm_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { PositioningView } from "../PositioningPage";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn() } }));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

const positioning = create(GtmPositioningSchema, { orgId: TEST_ORG, positioningMd: "Hosting for people who ship.\n\nOne command.", audiences: ["Solo founders", "Agencies"], updatedBy: "Ada", revision: 3, businessType: GtmBusinessType.DEVELOPER_TOOLS, businessModels: [GtmBusinessModel.SUBSCRIPTION] });
const unverified = create(GtmClaimSchema, { id: "c-1", orgId: TEST_ORG, text: "One static site per org is free", category: GtmClaimCategory.PRICING, status: GtmClaimStatus.UNVERIFIED, revision: 2 });
const verified = create(GtmClaimSchema, { id: "c-2", orgId: TEST_ORG, text: "Deploys finish in a minute", status: GtmClaimStatus.VERIFIED, verifiedBy: "Ada", sourceUrl: "https://docs.example/deploy", sourceKind: GtmClaimSourceKind.DOCS, revision: 1 });
const comparison = create(GtmClaimSchema, { id: "c-3", orgId: TEST_ORG, text: "Faster than the other one", category: GtmClaimCategory.COMPARISON, status: GtmClaimStatus.UNVERIFIED, revision: 1 });

const sourced = create(GtmClaimSchema, {
  id: "c-4", orgId: TEST_ORG, text: "Supports SAML SSO", category: GtmClaimCategory.CAPABILITY, status: GtmClaimStatus.SOURCED, revision: 1,
  sourceUrl: "https://github.com/acme/app/blob/0123456789abcdef0123456789abcdef01234567/sso.go#L10-L20", sourceKind: GtmClaimSourceKind.CODE,
  excerpt: "func EnableSAML(", createdByKind: GtmActorKind.AGENT,
});

const sources = create(GtmFirstPartySourcesSchema, { orgId: TEST_ORG, domains: ["acme.dev"], repos: ["github.com/acme/"], productNames: ["Acme"], revision: 2 });

const reads = {
  "GtmService.GetPositioning": { response: { positioning } },
  "GtmService.ListClaims": { response: { claims: [unverified, verified, comparison] } },
  "GtmService.GetFirstPartySources": { response: { sources } },
};

const drafted = create(GtmPositioningSchema, { ...positioning, positioningMd: "Hosting for teams who ship.\n\nOne command.", revision: 4, updatedByKind: GtmActorKind.AGENT });
const revisions = [
  create(GtmPositioningRevisionSchema, { orgId: TEST_ORG, revision: 4, positioningMd: drafted.positioningMd, audiences: drafted.audiences, businessType: drafted.businessType, businessModels: drafted.businessModels, actorKind: GtmActorKind.AGENT, actorUserId: "Ada" }),
  create(GtmPositioningRevisionSchema, { orgId: TEST_ORG, revision: 3, positioningMd: positioning.positioningMd, audiences: positioning.audiences, businessType: positioning.businessType, businessModels: positioning.businessModels, actorKind: GtmActorKind.PERSON, actorUserId: "Ada" }),
];

describe("PositioningView", () => {
  it("shows the positioning, its audiences and the facts", async () => {
    renderGtm(<PositioningView />, reads, { path: "/gtm/positioning" });
    expect(await screen.findByText("Solo founders")).toBeInTheDocument();
    expect(screen.getByText("Hosting for people who ship.")).toBeInTheDocument();
    expect(await screen.findByText("1 of 3 verified by a person. Claim checks accept verified facts, and sourced ones for first-party product claims only.")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: /^Verify:/ })).toHaveLength(2);
    // A fact's source opens in a new tab, without an opener.
    const source = screen.getByRole("link", { name: "Docs · docs.example" });
    expect(source).toHaveAttribute("href", "https://docs.example/deploy");
    expect(source).toHaveAttribute("target", "_blank");
    expect(source).toHaveAttribute("rel", "noopener noreferrer");
    // The header's asks: research facts, and draft from the code and site (shared/AskAgentButton).
    expect(screen.getByRole("button", { name: "Research facts" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Draft from our code and site" })).toBeInTheDocument();
  });

  it("saves an edit on the revision on screen", async () => {
    const update = vi.fn(() => ({ positioning }));
    renderGtm(<PositioningView />, { ...reads, "GtmService.UpdatePositioning": update }, { path: "/gtm/positioning" });
    fireEvent.click(await screen.findByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Positioning"), { target: { value: "New positioning." } });
    fireEvent.change(screen.getByLabelText(/Audiences/), { target: { value: "Solo founders,  Teams ," } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, expectedRevision: 3, positioningMd: "New positioning.", audiences: ["Solo founders", "Teams"] }));
    // The business profile goes with every save, unchanged when untouched.
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ businessType: GtmBusinessType.DEVELOPER_TOOLS, businessModels: [GtmBusinessModel.SUBSCRIPTION] }));
  });

  it("shows the business profile, and saves a type and several models", async () => {
    const update = vi.fn(() => ({ positioning }));
    renderGtm(<PositioningView />, { ...reads, "GtmService.UpdatePositioning": update }, { path: "/gtm/positioning" });
    const profile = await screen.findByTestId("gtm-business-profile");
    expect(within(profile).getByText("Developer tools")).toBeInTheDocument();
    expect(within(profile).getByText("Subscription")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Business type"), { target: { value: String(GtmBusinessType.B2B_SAAS) } });
    const models = screen.getByRole("group", { name: "Business models" });
    fireEvent.click(within(models).getByLabelText("Usage-based"));
    fireEvent.click(within(models).getByLabelText("Freemium"));
    fireEvent.click(within(models).getByLabelText("Subscription"));
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalled());
    const req = (update.mock.calls[0] as unknown[])[0] as UpdatePositioningRequest;
    expect(req.businessType).toBe(GtmBusinessType.B2B_SAAS);
    expect(req.businessModels).toEqual([GtmBusinessModel.USAGE_BASED, GtmBusinessModel.FREEMIUM]);
  });

  it("creates the positioning at revision 0 when there is none (an empty one at revision 0)", async () => {
    const update = vi.fn(() => ({ positioning }));
    renderGtm(
      <PositioningView />,
      { ...reads, "GtmService.GetPositioning": { response: { positioning: { orgId: TEST_ORG, revision: 0 } } }, "GtmService.UpdatePositioning": update },
      { path: "/gtm/positioning" },
    );
    expect(await screen.findByText(/No positioning yet/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByLabelText("Positioning"), { target: { value: "First." } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(update).toHaveBeenCalledWith(expect.objectContaining({ expectedRevision: 0, positioningMd: "First." })));
  });

  it("verifies a fact as a person, recording the source it was checked against", async () => {
    const upsert = vi.fn(() => ({ claim: { ...unverified, status: GtmClaimStatus.VERIFIED } }));
    renderGtm(<PositioningView />, { ...reads, "GtmService.UpsertClaim": upsert }, { path: "/gtm/positioning" });
    fireEvent.click(await screen.findByRole("button", { name: "Verify: One static site per org is free" }));
    const dialog = await screen.findByTestId("person-action-dialog-verify");
    expect(within(dialog).getByText("Only a person")).toBeInTheDocument();
    const confirm = screen.getByRole("button", { name: "Mark verified" });
    expect(confirm).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Source you checked it against"), { target: { value: "https://docs.example/pricing" } });
    fireEvent.click(confirm);
    await waitFor(() => expect(upsert).toHaveBeenCalled());
    expect(upsert).toHaveBeenCalledWith(
      expect.objectContaining({ orgId: TEST_ORG, id: "c-1", expectedRevision: 2, status: GtmClaimStatus.VERIFIED, sourceUrl: "https://docs.example/pricing", sourceKind: GtmClaimSourceKind.DOCS }),
    );
  });

  it("verifies a comparison only against a primary third-party source", async () => {
    const upsert = vi.fn(() => ({ claim: comparison }));
    renderGtm(<PositioningView />, { ...reads, "GtmService.UpsertClaim": upsert }, { path: "/gtm/positioning" });
    fireEvent.click(await screen.findByRole("button", { name: "Verify: Faster than the other one" }));
    fireEvent.change(await screen.findByLabelText("Source you checked it against"), { target: { value: "https://them.example/benchmarks" } });
    fireEvent.click(screen.getByRole("button", { name: "Mark verified" }));
    await waitFor(() => expect(upsert).toHaveBeenCalledWith(expect.objectContaining({ sourceKind: GtmClaimSourceKind.PRIMARY_THIRD_PARTY })));
  });

  it("badges a fact an agent verified, says how the server checked it, and lets a person verify it or mark it unverified", async () => {
    const byAgent = create(GtmClaimSchema, {
      id: "c-5", orgId: TEST_ORG, text: "Render's Starter plan costs $7 a month", category: GtmClaimCategory.COMPARISON, status: GtmClaimStatus.VERIFIED, revision: 2,
      sourceUrl: "https://render.example/pricing", sourceKind: GtmClaimSourceKind.PRIMARY_THIRD_PARTY, excerpt: "The Starter plan costs $7 per month",
      createdByKind: GtmActorKind.AGENT, verifiedBy: "Ada", verifiedByKind: GtmActorKind.AGENT, verificationMethod: GtmVerificationMethod.QUOTE_FOUND,
    });
    const upsert = vi.fn((_input: unknown) => ({ claim: create(GtmClaimSchema, { ...byAgent, status: GtmClaimStatus.UNVERIFIED, revision: 3 }) }));
    renderGtm(<PositioningView />, { ...reads, "GtmService.ListClaims": { response: { claims: [verified, byAgent] } }, "GtmService.UpsertClaim": upsert }, { path: "/gtm/positioning" });
    const badge = await screen.findByTestId("gtm-fact-agent-verified");
    expect(within(badge).getByText("Verified by agent")).toBeInTheDocument();
    expect(badge).toHaveTextContent("Quote found on render.example");
    expect(screen.getByText(/2 of 2 verified \(1 by an agent/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Verify: Render's Starter plan costs $7 a month" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Mark unverified: Deploys finish in a minute" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Mark unverified: Render's Starter plan costs $7 a month" }));
    await waitFor(() => expect(upsert).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, id: "c-5", expectedRevision: 2, status: GtmClaimStatus.UNVERIFIED })));
  });

  it("shows a sourced fact's evidence and excerpt, badges the agent's fact, and lets a person verify it", async () => {
    const upsert = vi.fn(() => ({ claim: { ...sourced, status: GtmClaimStatus.VERIFIED } }));
    renderGtm(<PositioningView />, { ...reads, "GtmService.ListClaims": { response: { claims: [sourced, verified] } }, "GtmService.UpsertClaim": upsert }, { path: "/gtm/positioning" });
    expect(await screen.findByText("1 of 2 verified by a person, 1 sourced. Claim checks accept verified facts, and sourced ones for first-party product claims only.")).toBeInTheDocument();
    expect(screen.getByText("Sourced, not verified")).toBeInTheDocument();
    expect(screen.getByTestId("gtm-fact-excerpt")).toHaveTextContent("func EnableSAML(");
    expect(screen.getByRole("link", { name: "Code · github.com" })).toHaveAttribute("href", sourced.sourceUrl);
    expect(screen.getAllByTestId("gtm-fact-source-host").map((e) => e.textContent)).toEqual([" · github.com", " · docs.example"]);
    expect(screen.getAllByText("Added by agent")).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Verify: Supports SAML SSO" }));
    fireEvent.click(await screen.findByRole("button", { name: "Mark verified" }));
    await waitFor(() =>
      expect(upsert).toHaveBeenCalledWith(expect.objectContaining({ id: "c-4", status: GtmClaimStatus.VERIFIED, sourceUrl: sourced.sourceUrl, sourceKind: GtmClaimSourceKind.CODE })),
    );
  });

  it("badges a positioning an agent drafted, shows its diff, and restores an earlier revision as a new one", async () => {
    const restore = vi.fn(() => ({ positioning }));
    renderGtm(
      <PositioningView />,
      {
        ...reads,
        "GtmService.GetPositioning": { response: { positioning: drafted } },
        "GtmService.ListPositioningRevisions": { response: { revisions } },
        "GtmService.RestorePositioningRevision": restore,
      },
      { path: "/gtm/positioning" },
    );
    expect(await screen.findByTestId("gtm-positioning-drafted-by-agent")).toHaveTextContent("Drafted by agent");
    const diff = await screen.findByTestId("gtm-positioning-diff");
    expect(within(diff).getByText("- Hosting for people who ship.")).toHaveAttribute("data-diff", "removed");
    expect(within(diff).getByText("+ Hosting for teams who ship.")).toHaveAttribute("data-diff", "added");
    fireEvent.click(screen.getByRole("button", { name: "Restore revision 3" }));
    await waitFor(() => expect(restore).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, revision: 3, expectedRevision: 4 })));
  });

  it("says who confirmed an agent's revision that changed a person's fields", async () => {
    const confirmed = [create(GtmPositioningRevisionSchema, { ...revisions[0], confirmedByPerson: true }), revisions[1]];
    renderGtm(
      <PositioningView />,
      { ...reads, "GtmService.GetPositioning": { response: { positioning: drafted } }, "GtmService.ListPositioningRevisions": { response: { revisions: confirmed } } },
      { path: "/gtm/positioning" },
    );
    expect(await screen.findByText("Agent, confirmed by Ada in chat")).toBeInTheDocument();
  });

  it("shows the first-party sources, and a person replaces them", async () => {
    const update = vi.fn((input: unknown) => {
      const req = input as UpdateFirstPartySourcesRequest;
      return { sources: create(GtmFirstPartySourcesSchema, { ...sources, domains: req.domains, repos: req.repos, productNames: req.productNames, revision: 3 }) };
    });
    renderGtm(<PositioningView />, { ...reads, "GtmService.UpdateFirstPartySources": update }, { path: "/gtm/positioning" });
    const listed = await screen.findByTestId("gtm-first-party-sources");
    expect(within(listed).getByText("acme.dev")).toBeInTheDocument();
    expect(within(listed).getByText("github.com/acme/")).toBeInTheDocument();
    expect(within(listed).getByText("Acme")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Edit first-party sources" }));
    fireEvent.change(screen.getByLabelText(/^Domains/), { target: { value: "acme.dev\ndocs.acme.io" } });
    fireEvent.change(screen.getByLabelText(/^Repos/), { target: { value: "github.com/acme/, gitlab.com/acme/" } });
    fireEvent.change(screen.getByLabelText(/^Product names/), { target: { value: "Acme\nAcme Cloud" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() =>
      expect(update).toHaveBeenCalledWith(expect.objectContaining({ orgId: TEST_ORG, expectedRevision: 2, domains: ["acme.dev", "docs.acme.io"], repos: ["github.com/acme/", "gitlab.com/acme/"], productNames: ["Acme", "Acme Cloud"] })),
    );
  });

  it("says nothing can be sourced until the first-party sources are set", async () => {
    renderGtm(<PositioningView />, { ...reads, "GtmService.GetFirstPartySources": { response: { sources: create(GtmFirstPartySourcesSchema, { orgId: TEST_ORG }) } } }, { path: "/gtm/positioning" });
    expect(await screen.findByTestId("gtm-first-party-empty")).toHaveTextContent("no fact can be sourced");
    expect(screen.queryByTestId("gtm-first-party-set-by")).toBeNull();
  });

  it("says who set the first-party sources: a person", async () => {
    const byPerson = create(GtmFirstPartySourcesSchema, { ...sources, updatedBy: "Ada", updatedByKind: GtmActorKind.PERSON });
    renderGtm(<PositioningView />, { ...reads, "GtmService.GetFirstPartySources": { response: { sources: byPerson } } }, { path: "/gtm/positioning" });
    expect(await screen.findByTestId("gtm-first-party-set-by")).toHaveTextContent("Set by Ada");
    expect(screen.queryByText("Set by an agent")).toBeNull();
  });

  it("marks first-party sources an agent set, with its chat, and a person can still edit them", async () => {
    const byAgent = create(GtmFirstPartySourcesSchema, { ...sources, updatedBy: "Ada", updatedByKind: GtmActorKind.AGENT, updatedChatId: "chat-7", confirmedByPerson: true });
    renderGtm(<PositioningView />, { ...reads, "GtmService.GetFirstPartySources": { response: { sources: byAgent } } }, { path: "/gtm/positioning" });
    const setBy = await screen.findByTestId("gtm-first-party-set-by");
    expect(within(setBy).getByText("Set by an agent")).toBeInTheDocument();
    expect(within(setBy).getByRole("link", { name: "in a chat for Ada" })).toHaveAttribute("href", expect.stringContaining("chat-7"));
    expect(setBy).toHaveTextContent("confirmed by Ada");
    expect(screen.getByRole("button", { name: "Edit first-party sources" })).toBeEnabled();
  });

  it("says an agent with an access token set them when there is no chat", async () => {
    const byToken = create(GtmFirstPartySourcesSchema, { ...sources, updatedBy: "Ada", updatedByKind: GtmActorKind.AGENT });
    renderGtm(<PositioningView />, { ...reads, "GtmService.GetFirstPartySources": { response: { sources: byToken } } }, { path: "/gtm/positioning" });
    const setBy = await screen.findByTestId("gtm-first-party-set-by");
    expect(setBy).toHaveTextContent("with Ada's access token");
    expect(within(setBy).queryByRole("link")).toBeNull();
  });

  it("shows no agent badge or diff for a person's positioning with no recorded history", async () => {
    renderGtm(<PositioningView />, reads, { path: "/gtm/positioning" });
    expect(await screen.findByText("Solo founders")).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-positioning-drafted-by-agent")).toBeNull();
    expect(screen.queryByTestId("gtm-positioning-diff")).toBeNull();
  });
});
