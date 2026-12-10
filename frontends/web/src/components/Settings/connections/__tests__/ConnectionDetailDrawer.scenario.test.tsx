// Copyright (c) 2026 Reliant Labs

/**
 * A connection's detail drawer against the shop fixture world's
 * connection-access overlays (fixtures/shop/overlays/connectionAccess.ts),
 * served the way fixture mode serves them: over the app pack, through a
 * read-only fixture transport that answers only the writes the overlay names.
 *
 *   admin    Access (grants, the agent-chat switch, grant with a review,
 *            revoke), Requests (approve after a review, the stale refusal,
 *            deny) and Activity (filters and pages)
 *   member   Activity alone, with the member's own rows
 *   empty    every tab's empty state
 */
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "@/lib/connect";
import type { Connection } from "@/hooks/connection-queries";
import type { MyOrg } from "@/services/controlPlane/orgs";

import { createFixtureTransport, defineFixturePack } from "@/fixtures/transport";
import { shopAppPack } from "@/fixtures/shop/app";
import { SHOP_READ_ONLY_MESSAGE } from "@/fixtures/shop/index";
import { SHOP_OVERLAYS } from "@/fixtures/shop/overlays";
import { ATTIO_CONNECTION_ID, connectionAccessWorld } from "@/fixtures/shop/overlays/connectionAccess";
import { demoNow, resetDemoNowForTests } from "@/fixtures/shop/shopStory";
import { APP_USER } from "@/fixtures/shop/workspace";

const mocks = vi.hoisted(() => ({ role: "admin" as string, apiKey: false, projectId: "shop-proj-shop" as string | null }));

vi.mock("@/hooks/useOrgs", async (importOriginal) => {
  const org = (): MyOrg => ({ id: "org-acme", name: "Acme", slug: "acme", role: mocks.role, isOwner: false, isDefault: true });
  return {
    ...(await importOriginal<typeof import("@/hooks/useOrgs")>()),
    useActiveOrg: () => ({ active: org(), orgs: [org()], activeOrgId: "org-acme" }),
  };
});
vi.mock("@/hooks/sharing-queries", () => ({
  useOrgMemberNames: () => new Map([["user-jon", "Jon"], ["user-maya", "Maya"], ["user-priya", "Priya"]]),
}));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => ({ id: "00000000-0000-4000-8000-00000000a1ec", isApiKey: mocks.apiKey }) }));
vi.mock("@/hooks/project-queries", () => ({
  useProjects: () => ({ projects: [{ id: "shop-proj-shop", name: "shop" }], isLoading: false, error: null, refetch: () => {} }),
}));
vi.mock("@/store/projectStore", () => ({
  useProjectStore: (select: (s: unknown) => unknown) => select({ currentProject: mocks.projectId ? { id: mocks.projectId } : null }),
}));
vi.mock("@/components/runs/useOpenRun", () => ({ useOpenRun: () => vi.fn() }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { ConnectionDetailDrawer } from "../ConnectionDetailDrawer";

const FIXED_NOW = Date.UTC(2026, 11, 9, 22, 0);

const attio: Connection = {
  id: ATTIO_CONNECTION_ID,
  integrationId: "http",
  authKind: "api_key",
  name: "Attio",
  accountLabel: "",
  senderId: "",
  status: "active",
  statusReason: "",
  isDefault: false,
  lastUsedAt: "",
  createdAt: "",
  ownerKind: "org",
  orgId: "org-acme",
};

let restore: () => void = () => {};
/** Change a workflow mid-review, as an edit saved meanwhile would (the overlay served by `serveWorld`). */
let editWorkflow: (workflowIdOrPath: string) => void = () => {};

function serve(overlay: "connection-access" | "connection-access-empty" | "connection-access-member") {
  const pack = defineFixturePack({ name: "test", extends: [shopAppPack({ now: FIXED_NOW }), SHOP_OVERLAYS[overlay]()] });
  restore = setTransport(createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE }));
}

function serveWorld() {
  const world = connectionAccessWorld("full");
  editWorkflow = world.edit;
  const pack = defineFixturePack({ name: "test", extends: [shopAppPack({ now: FIXED_NOW }), world.pack] });
  restore = setTransport(createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE }));
}

function renderDrawer(initialTab?: "access" | "requests" | "activity") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <ConnectionDetailDrawer
        open
        onClose={() => {}}
        connection={attio}
        label="Attio"
        integrationName="HTTP"
        orgName="Acme"
        canAdminister={mocks.role === "admin"}
        initialTab={initialTab}
      />
    </QueryClientProvider>,
  );
}

const drawer = () => screen.getByRole("dialog", { name: "Attio" });
const tab = (name: RegExp) => within(drawer()).getByRole("tab", { name });

beforeEach(() => {
  resetDemoNowForTests(FIXED_NOW);
  mocks.role = "admin";
  mocks.apiKey = false;
  mocks.projectId = "shop-proj-shop";
});
afterEach(() => {
  restore();
  resetDemoNowForTests();
});

describe("connection detail drawer: an admin", () => {
  beforeEach(() => serve("connection-access"));

  it("offers Access, Requests (with its count) and Activity, and names the hosts it is sent to", async () => {
    renderDrawer();
    expect(await screen.findByRole("tab", { name: /^Access/ })).toBeInTheDocument();
    await waitFor(() => expect(tab(/^Requests/)).toHaveTextContent("2"));
    expect(tab(/^Activity/)).toBeInTheDocument();
    expect(screen.getByTestId("connection-hosts")).toHaveTextContent("api.attio.com");
  });

  it("lists each live grant with its version and who approved it", async () => {
    renderDrawer("access");
    const grant = await screen.findByTestId("grant-shop-grant-crm");
    expect(grant).toHaveTextContent("CRM sync to Attio");
    expect(grant).toHaveTextContent("Account workflow");
    expect(grant).toHaveTextContent(/wfc1:3f9a1c…/);
    expect(grant).toHaveTextContent(/version approved .+ by Jon/);
    const report = screen.getByTestId("grant-shop-grant-report");
    expect(report).toHaveTextContent("Project shop · .reliant/workflows/weekly-pipeline-report.yaml");
    expect(report).toHaveTextContent(/version approved .+ by you/);
  });

  it("turns members' agent chats on with the switch", async () => {
    renderDrawer("access");
    const toggle = await screen.findByRole("switch", { name: /Members' agent chats may use it/ });
    expect(toggle).not.toBeChecked();
    await userEvent.click(toggle);
    await waitFor(() => expect(screen.getByRole("switch", { name: /Members' agent chats may use it/ })).toBeChecked());
  });

  it("revokes a grant only after confirming", async () => {
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Revoke CRM sync to Attio" }));
    const confirm = await screen.findByRole("dialog", { name: /Revoke CRM sync to Attio\?/ });
    expect(screen.getByTestId("grant-shop-grant-crm")).toBeInTheDocument();
    await userEvent.click(within(confirm).getByRole("button", { name: "Revoke grant" }));
    await waitFor(() => expect(screen.queryByTestId("grant-shop-grant-crm")).toBeNull());
    expect(screen.getByTestId("grant-shop-grant-report")).toBeInTheDocument();
  });

  it("grants a workflow after reviewing its exact definition, with the steps that use the connection picked out", async () => {
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Grant to workflow…" }));
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: /Enrich new leads \(shared by Maya\)/ })).toBeInTheDocument());
    expect(within(dialog).getByRole("button", { name: "Review" })).toBeDisabled();
    await userEvent.selectOptions(picker, "shop-wfd-lead-enrich");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));

    const review = await within(dialog).findByTestId("digest-review");
    expect(within(review).getByTestId("digest-version")).toHaveTextContent("wfc1:9c4e2b…");
    expect(within(review).getByTestId("digest-ref-find_company")).toHaveTextContent(/HTTP request.*api\.attio\.com/);
    expect(within(review).getByTestId("digest-ref-research")).toHaveTextContent(/LLM call.*api\.attio\.com/);
    // Both steps' blocks are highlighted in the YAML, and only they.
    const yaml = within(review).getByTestId("digest-yaml");
    const marked = yaml.querySelectorAll("[data-highlighted]");
    expect(marked.length).toBeGreaterThan(4);
    expect([...marked].map((line) => line.textContent).join("\n")).toContain("- id: find_company");
    expect([...marked].map((line) => line.textContent).join("\n")).not.toContain("- id: signups");

    await userEvent.click(within(dialog).getByRole("button", { name: "Grant" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Grant Attio to a workflow" })).toBeNull());
    await waitFor(() => expect(screen.getByRole("list", { name: "Workflows that may use it" })).toHaveTextContent("Enrich new leads"));
  });

  it("marks a step whose host is not one of the connection's allowed hosts", async () => {
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Grant to workflow…" }));
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: /Enrich new leads/ })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "shop-wfd-lead-enrich");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    const note = await within(dialog).findByTestId("digest-ref-log_note");
    expect(note).toHaveTextContent("app.attio.com· not allowed");
    expect(note.querySelector("[data-allowed]")).toHaveAttribute("data-allowed", "false");
    expect(within(dialog).getByTestId("digest-ref-find_company").querySelector("[data-allowed]")).toHaveAttribute("data-allowed", "true");
    // One line above the buttons says so, and Grant stays on: the platform refuses that request whatever is granted.
    const footer = within(dialog).getByTestId("modal-footer");
    expect(within(footer).getByTestId("refused-steps-warning")).toHaveTextContent(
      "1 step would be refused at run time: app.attio.com isn't an allowed host for Attio. Granting is still safe; fix the workflow, or use a connection that allows that host.",
    );
    await waitFor(() => expect(within(footer).getByRole("button", { name: "Grant" })).toBeEnabled());
  });

  it("shows an LLM step's reach as the connection's allowed hosts, never a host of its own", async () => {
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Grant to workflow…" }));
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: /Enrich new leads/ })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "shop-wfd-lead-enrich");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    const research = await within(dialog).findByTestId("digest-ref-research");
    expect(research).toHaveTextContent("LLM call");
    expect(within(research).getByTestId("model-chosen-hosts")).toHaveTextContent("model picks the URL, toapi.attio.com");
    // The step binds the connection for its http__request tool, and the definition shows it.
    expect(within(dialog).getByTestId("digest-yaml")).toHaveTextContent("connections:");
    expect(within(dialog).getByTestId("digest-note-research")).toHaveTextContent("the model picks each URL; only api.attio.com can receive it");
  });

  it("grants a project workflow by project and file", async () => {
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Grant to workflow…" }));
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    await userEvent.click(within(dialog).getByRole("radio", { name: "Project workflow" }));
    await userEvent.selectOptions(within(dialog).getByLabelText("Project"), "shop-proj-shop");
    const file = within(dialog).getByLabelText("Workflow file");
    await waitFor(() => expect(within(file).getByRole("option", { name: "CRM sync (project copy)" })).toBeInTheDocument());
    await userEvent.selectOptions(file, ".reliant/workflows/crm-sync.yaml");
    // The file ListWorkflows reports for it, not a guess.
    expect(within(dialog).getByTestId("grant-path")).toHaveTextContent(".reliant/workflows/crm-sync.yaml");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    expect(await within(dialog).findByTestId("digest-ref-upsert_company")).toHaveTextContent("api.attio.com");
  });

  it("lists the requests waiting, and approves one after the same review", async () => {
    renderDrawer("requests");
    const request = await screen.findByTestId("request-shop-req-enrich");
    expect(request).toHaveTextContent("Enrich new leads");
    expect(request).toHaveTextContent("wfc1:9c4e2b…");
    expect(request).toHaveTextContent("asked by Maya");
    expect(within(request).getByRole("button", { name: /Open run shop-wf-enrich-0007/ })).toBeInTheDocument();

    await userEvent.click(within(request).getByRole("button", { name: "Review and approve Enrich new leads" }));
    const dialog = await screen.findByRole("dialog", { name: "Approve Enrich new leads?" });
    expect(await within(dialog).findByTestId("digest-ref-find_company")).toBeInTheDocument();
    // The same refused-steps line as the grant dialog, above the buttons, and Approve still on.
    const footer = within(dialog).getByTestId("modal-footer");
    expect(within(footer).getByTestId("refused-steps-warning")).toHaveTextContent("1 step would be refused at run time: app.attio.com isn't an allowed host for Attio.");
    await waitFor(() => expect(within(footer).getByRole("button", { name: "Approve" })).toBeEnabled());
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(screen.queryByTestId("request-shop-req-enrich")).toBeNull());
    expect(screen.getByTestId("request-shop-req-crmp")).toBeInTheDocument();
  });

  it("says so, and drops the request, when the workflow changed since it was requested", async () => {
    renderDrawer("requests");
    const request = await screen.findByTestId("request-shop-req-crmp");
    await userEvent.click(within(request).getByRole("button", { name: /Review and approve CRM sync/ }));
    const dialog = await screen.findByRole("dialog", { name: /Approve CRM sync \(project copy\)\?/ });
    await within(dialog).findByTestId("digest-review");
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
    expect(await within(dialog).findByTestId("approve-stale")).toHaveTextContent(/workflow changed since this request/);
    expect(within(dialog).queryByRole("button", { name: "Approve" })).toBeNull();
    await waitFor(() => expect(screen.queryByTestId("request-shop-req-crmp")).toBeNull());
  });

  it("reviews a request as its run had it: one definition per workflow, each step highlighted in its own, presets, and a step that may use it", async () => {
    renderDrawer("requests");
    const request = await screen.findByTestId("request-shop-req-enrich");
    await userEvent.click(within(request).getByRole("button", { name: "Review and approve Enrich new leads" }));
    const dialog = await screen.findByRole("dialog", { name: "Approve Enrich new leads?" });
    const review = await within(dialog).findByTestId("digest-review");
    // Two definitions, keyed by ref: the root, and the project workflow it runs.
    expect(within(review).getByTestId("digest-definition-enrich-new-leads")).toBeInTheDocument();
    const child = within(review).getByTestId("digest-definition-project://attio-upsert");
    expect(child).toHaveTextContent(".reliant/workflows/attio-upsert.yaml");
    const linesOf = (testId: string, kind = "true") =>
      [...within(review).getByTestId(testId).querySelectorAll(`[data-highlighted="${kind}"]`)].map((l) => l.textContent ?? "").join("\n");
    // The root highlights its own steps, at its own lines, and none of the child's.
    expect(linesOf("digest-yaml")).toContain("- id: find_company");
    expect(linesOf("digest-yaml")).not.toContain("add_to_list");
    // The child highlights its steps at their lines in the child's definition.
    expect(linesOf("digest-yaml-project://attio-upsert")).toContain("- id: add_to_list");
    // A step whose connection is an input may use Attio: listed, and highlighted in the warning style.
    expect(within(review).getByTestId("digest-may-name-upsert_company")).toHaveTextContent("may use Attio (chosen at run time)");
    expect(linesOf("digest-yaml-project://attio-upsert", "may")).toContain("- id: upsert_company");
    expect(within(review).getByTestId("digest-ref-upsert_company")).toHaveTextContent("in project://attio-upsert");
    // The presets it chooses at run time, by name and short hash.
    const presets = within(review).getByTestId("digest-presets");
    expect(presets).toHaveTextContent("upsert-careful");
    expect(presets).toHaveTextContent("sha256:5a1e09…");
    // Each preset's definition, read-only and collapsed until opened.
    const careful = within(presets).getByTestId("digest-preset-upsert-careful");
    await userEvent.click(within(careful).getByText("upsert-careful"));
    expect(within(careful).getByLabelText("Definition of preset upsert-careful")).toHaveTextContent("dry_run: true");
  });

  it("asks which project an account workflow runs in when none is open, and previews it there", async () => {
    mocks.projectId = null;
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Grant to workflow…" }));
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: /Enrich new leads/ })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "shop-wfd-lead-enrich");
    // It runs another workflow: read with no project it has no digest, so the project is asked for.
    const runsIn = await within(dialog).findByLabelText("Runs in project");
    expect(runsIn).toHaveValue("");
    expect(within(dialog).getByRole("button", { name: "Review" })).toBeDisabled();

    await userEvent.selectOptions(runsIn, "shop-proj-shop");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    expect(await within(dialog).findByTestId("grant-run-project")).toHaveTextContent("Sub-workflows resolved from project shop");
    expect(await within(dialog).findByTestId("digest-review")).toBeInTheDocument();
    expect(within(dialog).queryByTestId("digest-unavailable")).toBeNull();
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
  });

  it("starts an account workflow's project at the open one", async () => {
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Grant to workflow…" }));
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: /Enrich new leads/ })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "shop-wfd-lead-enrich");
    expect(await within(dialog).findByLabelText("Runs in project")).toHaveValue("shop-proj-shop");
  });

  it("grants the Attio sync, which runs no other workflow, with no project asked", async () => {
    mocks.projectId = null;
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Grant to workflow…" }));
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: /CRM sync to Attio/ })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "shop-wfd-crm-sync");
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Review" })).toBeEnabled());
    expect(within(dialog).queryByLabelText("Runs in project")).toBeNull();
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    await within(dialog).findByTestId("digest-review");
    expect(within(dialog).queryByTestId("grant-run-project")).toBeNull();
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
  });

  it("denies a request at once", async () => {
    renderDrawer("requests");
    const request = await screen.findByTestId("request-shop-req-enrich");
    await userEvent.click(within(request).getByRole("button", { name: "Deny Enrich new leads" }));
    await waitFor(() => expect(screen.queryByTestId("request-shop-req-enrich")).toBeNull());
  });

  it("pages the activity, 25 at a time, and never shows a path", async () => {
    renderDrawer("activity");
    const table = await screen.findByRole("table", { name: "Activity of Attio" });
    expect(within(table).getAllByRole("row")).toHaveLength(26);
    expect(table).toHaveTextContent("api.attio.com");
    expect(table.textContent).not.toMatch(/\/v2\//);
    await userEvent.click(screen.getByRole("button", { name: "Older" }));
    await waitFor(() => expect(within(screen.getByRole("table", { name: "Activity of Attio" })).getAllByRole("row")).toHaveLength(8));
    expect(screen.getByText("Page 2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Older" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Newer" }));
    await waitFor(() => expect(within(screen.getByRole("table", { name: "Activity of Attio" })).getAllByRole("row")).toHaveLength(26));
  });

  it("filters the activity by kind, by run and by time", async () => {
    renderDrawer("activity");
    await screen.findByRole("table", { name: "Activity of Attio" });
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Kind" }), "denied");
    await waitFor(() => expect(within(screen.getByRole("table", { name: "Activity of Attio" })).getAllByRole("row")).toHaveLength(4));
    expect(screen.getByRole("table", { name: "Activity of Attio" })).toHaveTextContent("Host not in the allowed list");
    // A request refused for its host shows the host it was aimed at, marked refused.
    const refused = within(screen.getByRole("table", { name: "Activity of Attio" })).getByText("Host not in the allowed list").closest("tr")!;
    const host = refused.querySelector('[data-testid^="event-host-"]')!;
    expect(host).toHaveTextContent("app.attio.com (refused)");
    expect(refused).toHaveTextContent("POST");

    await userEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    await userEvent.type(screen.getByLabelText("Run"), "shop-wf-enrich-0007{Enter}");
    await waitFor(() => expect(within(screen.getByRole("table", { name: "Activity of Attio" })).getAllByRole("row")).toHaveLength(3));

    await userEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    // "Last hour" is counted from the clock, which the pack pins.
    vi.spyOn(Date, "now").mockReturnValue(FIXED_NOW);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Since" }), "1h");
    vi.mocked(Date.now).mockRestore();
    // 12 and 25 and 50 minutes ago: the CRM sync's two requests, maya's denial and request, Alex's agent chat.
    await waitFor(() => expect(within(screen.getByRole("table", { name: "Activity of Attio" })).getAllByRole("row")).toHaveLength(6));
  });
});

describe("connection detail drawer: a grant names the version reviewed", () => {
  beforeEach(() => serveWorld());

  it("is refused when the workflow changed mid-review, and needs the new version reviewed", async () => {
    renderDrawer("access");
    await userEvent.click(await screen.findByRole("button", { name: "Grant to workflow…" }));
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: /Enrich new leads/ })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "shop-wfd-lead-enrich");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    expect(await within(dialog).findByTestId("digest-version")).toHaveTextContent("wfc1:9c4e2b…");

    editWorkflow("shop-wfd-lead-enrich");
    await userEvent.click(within(dialog).getByRole("button", { name: "Grant" }));
    // The server refuses the reviewed digest; the dialog reads the new version and asks for a new review.
    const banner = await within(dialog).findByTestId("grant-changed");
    await waitFor(() => expect(banner).toHaveTextContent("Below is its new version"));
    expect(within(dialog).getByTestId("digest-version")).not.toHaveTextContent("wfc1:9c4e2b…");
    expect(within(dialog).getByRole("button", { name: "Grant" })).toBeDisabled();
    // The drawer behind the dialog is hidden from assistive tech while the dialog is open.
    expect(screen.getByRole("list", { name: "Workflows that may use it", hidden: true })).not.toHaveTextContent("Enrich new leads");

    await userEvent.click(within(banner).getByRole("button", { name: "I have reviewed the new version" }));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
    await userEvent.click(within(dialog).getByRole("button", { name: "Grant" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Grant Attio to a workflow" })).toBeNull());
    await waitFor(() => expect(screen.getByRole("list", { name: "Workflows that may use it" })).toHaveTextContent("Enrich new leads"));
  });
});

describe("connection detail drawer: an API-key session", () => {
  beforeEach(() => {
    mocks.apiKey = true;
    serve("connection-access");
  });

  it("administers nothing, even for an admin: Activity alone", async () => {
    renderDrawer("access");
    await screen.findByRole("table", { name: "Activity of Attio" });
    expect(within(drawer()).getAllByRole("tab").map((t) => t.textContent)).toEqual(["Activity"]);
    expect(screen.queryByRole("button", { name: "Grant to workflow…" })).toBeNull();
  });
});

describe("connection detail drawer: a member", () => {
  beforeEach(() => {
    mocks.role = "member";
    serve("connection-access-member");
  });

  it("shows Activity alone, with the member's own rows, and no action", async () => {
    renderDrawer("access");
    const table = await screen.findByRole("table", { name: "Activity of Attio" });
    expect(within(drawer()).getAllByRole("tab").map((t) => t.textContent)).toEqual(["Activity"]);
    expect(screen.getByText(/Your own uses of Attio/)).toBeInTheDocument();
    expect(within(table).getAllByRole("row")).toHaveLength(5);
    expect(table).not.toHaveTextContent("CRM sync to Attio");
    expect(screen.queryByRole("button", { name: "Grant to workflow…" })).toBeNull();
    expect(screen.queryByRole("switch")).toBeNull();
    expect(APP_USER.id).toBe("00000000-0000-4000-8000-00000000a1ec");
  });
});

describe("connection detail drawer: nothing granted, asked or used", () => {
  beforeEach(() => serve("connection-access-empty"));

  it("says so on every tab", async () => {
    renderDrawer("access");
    expect(await screen.findByTestId("access-empty")).toHaveTextContent("No workflow may use Attio yet.");
    await userEvent.click(tab(/^Requests/));
    expect(await screen.findByTestId("requests-empty")).toHaveTextContent("No requests waiting.");
    await userEvent.click(tab(/^Activity/));
    expect(await screen.findByTestId("activity-empty")).toHaveTextContent("Attio has not been used yet.");
  });
});
