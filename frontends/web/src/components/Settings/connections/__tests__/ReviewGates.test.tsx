// Copyright (c) 2026 Reliant Labs

/**
 * When Approve and Grant come on: only for a complete review of exactly the
 * version that will be bound. A failed or loading preview, a request with no
 * digest, a preview of another version, an allowed-hosts list not yet read, or
 * a digest that changed while the admin was reviewing each keep them off. And
 * a drawer whose connection cannot be read says so, with a retry.
 */
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { connectionServiceKeys } from "@/hooks/connection-service-hooks_gen";
import type { Connection } from "@/hooks/connection-queries";
import type { ConnectionGrantRequest } from "@/hooks/connection-access-queries";

const mocks = vi.hoisted(() => ({
  preview: vi.fn(),
  grant: vi.fn(),
  decide: vi.fn(),
  getConnection: vi.fn(),
  projects: [{ id: "p1", name: "shop" }] as { id: string; name: string }[],
  currentProjectId: "p1" as string | null,
  shared: [] as Record<string, unknown>[],
}));

vi.mock("@/hooks/sharing-queries", () => ({ useOrgMemberNames: () => new Map([["u-maya", "Maya"]]) }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => ({ id: "u-alex", isApiKey: false }) }));
vi.mock("@/hooks/project-queries", () => ({ useProjects: () => ({ projects: mocks.projects, isLoading: false, error: null, refetch: () => {} }) }));
vi.mock("@/store/projectStore", () => ({
  useProjectStore: (select: (s: unknown) => unknown) => select({ currentProject: mocks.currentProjectId ? { id: mocks.currentProjectId } : null }),
}));
vi.mock("@/components/runs/useOpenRun", () => ({ useOpenRun: () => vi.fn() }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { ApproveRequestDialog } from "../ConnectionRequestsTab";
import { GrantWorkflowDialog } from "../GrantWorkflowDialog";
import { ConnectionDetailDrawer } from "../ConnectionDetailDrawer";
import { ConnectionActivityTab } from "../ConnectionActivityTab";

const DIGEST = "wfc1:9c4e2b6a17f05d38";
const YAML = "nodes:\n  - id: find_company\n    uses: http/request@1\n    with:\n      connection: attio\n      url: https://api.attio.com/v2/x\n";
const previewOf = (digest = DIGEST) => ({
  definitionDigest: digest,
  yaml: YAML,
  displayName: "Enrich new leads",
  references: [{ workflowRef: "", nodeId: "find_company", nodeKind: "http/request@1", urlHosts: ["api.attio.com"], line: 2 }],
});

const connection: Connection = {
  id: "conn-attio", integrationId: "http", authKind: "api_key", name: "Attio", accountLabel: "", senderId: "", status: "active",
  statusReason: "", isDefault: false, lastUsedAt: "", createdAt: "", ownerKind: "org", orgId: "org-acme",
};

const request = (digest = DIGEST): ConnectionGrantRequest => ({
  id: "req-1",
  connectionId: "conn-attio",
  workflow: { source: "account", workflowId: "wfd-1", projectId: "", path: "", digest, displayName: "Enrich new leads" },
  requestedBy: "u-maya",
  runId: "",
  status: "pending",
  createdAt: "2026-12-09T21:35:00Z",
});

let queryClient: QueryClient;
function renderIn(node: React.ReactNode) {
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(<QueryClientProvider client={queryClient}>{node}</QueryClientProvider>);
}

beforeEach(() => {
  for (const fn of [mocks.preview, mocks.grant, mocks.decide, mocks.getConnection]) fn.mockReset();
  mocks.projects = [{ id: "p1", name: "shop" }];
  mocks.currentProjectId = "p1";
  mocks.shared = [];
  mocks.preview.mockResolvedValue(previewOf());
  mocks.grant.mockResolvedValue({});
  mocks.decide.mockResolvedValue({});
  mocks.getConnection.mockResolvedValue({ connection: { id: "conn-attio", accessMode: 2, allowedHosts: ["api.attio.com"] } });
  setTransport(
    mockTransport({
      "ConnectionService.PreviewWorkflowDigest": (req) => mocks.preview(req),
      "ConnectionService.GrantConnection": (req) => mocks.grant(req),
      "ConnectionService.DecideConnectionGrantRequest": (req) => mocks.decide(req),
      "ConnectionService.GetConnection": (req) => mocks.getConnection(req),
      "ConnectionService.ListConnectionEvents": () => ({ events: [] }),
      "ConnectionService.ListConnectionGrantRequests": () => ({ requests: [] }),
      "ConnectionService.ListConnectionGrants": () => ({ grants: [] }),
      "WorkflowService.ListWorkflows": () => ({ workflows: [{ name: "enrich", title: "Enrich new leads", source: "user", draftId: "wfd-1", orgId: "org-acme" }] }),
      "SharingService.ListSharedWorkflowDrafts": () => ({ workflows: mocks.shared }),
    }),
  );
});

function approveDialog(r: ConnectionGrantRequest, allowedHosts: readonly string[] | null = ["api.attio.com"]) {
  renderIn(<ApproveRequestDialog request={r} onClose={() => {}} connection={connection} connectionName="Attio" allowedHosts={allowedHosts} personName={() => undefined} />);
  return screen.findByRole("dialog", { name: "Approve Enrich new leads?" });
}

describe("Approve", () => {
  it("comes on for a complete review of the requested version", async () => {
    const dialog = await approveDialog(request());
    await within(dialog).findByTestId("digest-review");
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Approve" })).toBeEnabled());
  });

  it("stays off when the preview failed, and says why", async () => {
    mocks.preview.mockRejectedValue(new ConnectError("workflow not found", Code.NotFound));
    const dialog = await approveDialog(request());
    expect(await within(dialog).findByTestId("digest-error")).toHaveTextContent("workflow not found");
    expect(within(dialog).getByRole("button", { name: "Approve" })).toBeDisabled();
  });

  it("stays off for a request that names no version", async () => {
    const dialog = await approveDialog(request(""));
    await within(dialog).findByTestId("digest-review");
    expect(within(dialog).getByTestId("approve-no-digest")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Approve" })).toBeDisabled();
  });

  it("stays off when the workflow is now another version", async () => {
    mocks.preview.mockResolvedValue(previewOf("wfc1:0000aaaa1111"));
    const dialog = await approveDialog(request());
    expect(await within(dialog).findByTestId("approve-stale")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Approve" })).toBeDisabled();
  });

  it("shows hidden and direction-changing characters as escapes, with a warning", async () => {
    mocks.preview.mockResolvedValue({ ...previewOf(), yaml: `${YAML}      note: "safe\u202Eexe.cod"\n` });
    const dialog = await approveDialog(request());
    expect(await within(dialog).findByTestId("digest-hidden-chars")).toBeInTheDocument();
    expect(within(dialog).getByTestId("digest-yaml")).toHaveTextContent('note: "safe<U+202E>exe.cod"');
  });

  it("names the workflow with its hidden characters shown, in the title and the review", async () => {
    mocks.preview.mockResolvedValue({ ...previewOf(), displayName: "Enrich\u202Eexe.sdael" });
    renderIn(
      <ApproveRequestDialog
        request={{ ...request(), workflow: { ...request().workflow!, displayName: "Enrich\u202Eexe.sdael" } }}
        onClose={() => {}}
        connection={connection}
        connectionName="Attio"
        allowedHosts={["api.attio.com"]}
        personName={() => undefined}
      />,
    );
    const dialog = await screen.findByRole("dialog", { name: /^Approve Enrich\s*<U\+202E>\s*exe\.sdael\?$/ });
    expect(await within(dialog).findByTestId("digest-hidden-chars")).toBeInTheDocument();
  });

  it("shows a hidden character in a step's id and its host, and warns of it", async () => {
    mocks.preview.mockResolvedValue({
      ...previewOf(),
      references: [{ workflowRef: "", nodeId: "find\u200Bcompany", nodeKind: "http/request@1", urlHosts: ["api.attio.com\u{E0041}"], line: 2 }],
    });
    const dialog = await approveDialog(request());
    expect(await within(dialog).findByTestId("digest-hidden-chars")).toBeInTheDocument();
    const ref = within(dialog).getByTestId("digest-ref-find\u200Bcompany");
    expect(ref).toHaveTextContent("find<U+200B>company");
    expect(ref).toHaveTextContent("api.attio.com<U+E0041>");
  });

  it("opens a few definitions all, and past three counts the collapsed ones by the button", async () => {
    const def = (workflowRef: string) => ({ workflowRef, yaml: workflowRef ? `nodes: [] # ${workflowRef}\n` : YAML, source: "project", path: "" });
    const ref = previewOf().references[0]!;
    mocks.preview.mockResolvedValue({ ...previewOf(), definitions: [def(""), def("a"), def("b")] });
    let dialog = await approveDialog(request());
    await within(dialog).findByTestId("digest-review");
    for (const id of ["digest-definition-root", "digest-definition-a", "digest-definition-b"]) expect(within(dialog).getByTestId(id)).toHaveAttribute("open");
    expect(within(dialog).queryByTestId("collapsed-definitions")).toBeNull();

    cleanup();
    const inB = { ...ref, workflowRef: "b", nodeId: "call_b" };
    mocks.preview.mockResolvedValue({ ...previewOf(), definitions: [def(""), def("a"), def("b"), def("c")], references: [ref, inB] });
    dialog = await approveDialog(request());
    await within(dialog).findByTestId("digest-review");
    expect(within(dialog).getByTestId("digest-definition-root")).toHaveAttribute("open");
    expect(within(dialog).getByTestId("digest-definition-b")).toHaveAttribute("open");
    expect(within(dialog).getByTestId("digest-definition-a")).not.toHaveAttribute("open");
    expect(within(dialog).getByTestId("collapsed-definitions")).toHaveTextContent("2 more definitions collapsed — the version covers them");

    // The count follows the sections as they are opened and closed.
    await userEvent.click(within(within(dialog).getByTestId("digest-definition-a")).getByText("a"));
    await waitFor(() => expect(within(dialog).getByTestId("collapsed-definitions")).toHaveTextContent("1 more definition collapsed — the version covers them"));
    await userEvent.click(within(within(dialog).getByTestId("digest-definition-c")).getByText("c"));
    await waitFor(() => expect(within(dialog).queryByTestId("collapsed-definitions")).toBeNull());
    await userEvent.click(within(within(dialog).getByTestId("digest-definition-root")).getByText("Enrich new leads"));
    await waitFor(() => expect(within(dialog).getByTestId("collapsed-definitions")).toHaveTextContent("1 more definition collapsed"));
  });

  it("stays off until the connection's allowed hosts are known, and marks no host meanwhile", async () => {
    const dialog = await approveDialog(request(), null);
    const ref = await within(dialog).findByTestId("digest-ref-find_company");
    expect(ref.querySelector("[data-allowed]")).toHaveAttribute("data-allowed", "unknown");
    expect(within(dialog).getByRole("button", { name: "Approve" })).toBeDisabled();
  });
});

describe("Grant", () => {
  async function review() {
    renderIn(<GrantWorkflowDialog open onClose={() => {}} connection={connection} connectionName="Attio" allowedHosts={["api.attio.com"]} memberName={() => undefined} />);
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: "Enrich new leads" })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "wfd-1");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    return dialog;
  }

  it("sends the digest the admin reviewed", async () => {
    const dialog = await review();
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
    await userEvent.click(within(dialog).getByRole("button", { name: "Grant" }));
    await waitFor(() => expect(mocks.grant).toHaveBeenCalledWith(expect.objectContaining({ connectionId: "conn-attio", reviewedDigest: DIGEST, ownerOrgId: "org-acme" })));
  });

  it("stays off when the preview failed", async () => {
    mocks.preview.mockRejectedValue(new ConnectError("no workflow", Code.NotFound));
    const dialog = await review();
    expect(await within(dialog).findByTestId("digest-error")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Grant" })).toBeDisabled();
  });

  it("asks for a new review when a re-read shows another version, then sends that one", async () => {
    const dialog = await review();
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
    mocks.preview.mockResolvedValue(previewOf("wfc1:ffff00001111"));
    await queryClient.invalidateQueries({ queryKey: connectionServiceKeys.previewWorkflowDigest.all });
    const banner = await within(dialog).findByTestId("grant-changed");
    expect(within(dialog).getByRole("button", { name: "Grant" })).toBeDisabled();
    await userEvent.click(within(banner).getByRole("button", { name: "I have reviewed the new version" }));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
    await userEvent.click(within(dialog).getByRole("button", { name: "Grant" }));
    await waitFor(() => expect(mocks.grant).toHaveBeenCalledWith(expect.objectContaining({ reviewedDigest: "wfc1:ffff00001111" })));
  });
});

describe("the drawer, when the connection cannot be read", () => {
  it("says so with a retry, rather than narrowing to Activity", async () => {
    mocks.getConnection.mockRejectedValueOnce(new ConnectError("backend down", Code.Unavailable));
    renderIn(<ConnectionDetailDrawer open onClose={() => {}} connection={connection} label="Attio" integrationName="HTTP" orgName="Acme" canAdminister />);
    const card = await screen.findByTestId("connection-detail-error");
    expect(card).toHaveTextContent("backend down");
    expect(screen.queryByRole("tab")).toBeNull();
    await userEvent.click(within(card).getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("tab", { name: /^Access/ })).toBeInTheDocument();
  });
});

describe("the reviewed digest", () => {
  it("is what an approval sends, after a preview by the request's id", async () => {
    const dialog = await approveDialog(request());
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Approve" })).toBeEnabled());
    expect(mocks.preview).toHaveBeenCalledWith(expect.objectContaining({ requestId: "req-1" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(mocks.decide).toHaveBeenCalledWith(expect.objectContaining({ id: "req-1", approve: true, reviewedDigest: DIGEST })));
  });

  it("is never sent with a denial", async () => {
    const { ConnectionGrantCard } = await import("@/components/Chat/ConnectionGrantCard");
    renderIn(
      <ConnectionGrantCard
        data={{ requestId: "req-1", connectionId: "conn-attio", connectionName: "Attio", orgId: "", ownerUserId: "u-alex", workflow: request().workflow!, requestedBy: "u-maya", runId: "", requestedAt: "", status: "pending" }}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Deny" }));
    await waitFor(() => expect(mocks.decide).toHaveBeenCalled());
    expect(mocks.decide.mock.calls[0][0].reviewedDigest).toBeUndefined();
  });

  it("refused as missing (review_required) reads the review again and asks for it", async () => {
    mocks.decide.mockRejectedValueOnce(new ConnectError("review first", Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_review_required" }));
    const dialog = await approveDialog(request());
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Approve" })).toBeEnabled());
    const reads = mocks.preview.mock.calls.length;
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
    expect(await within(dialog).findByText("Could not approve: Review the workflow below before approving it.")).toBeInTheDocument();
    await waitFor(() => expect(mocks.preview.mock.calls.length).toBeGreaterThan(reads));
    // From the review read again, the approval goes through, with the digest.
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Approve" })).toBeEnabled());
    await userEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(mocks.decide).toHaveBeenLastCalledWith(expect.objectContaining({ reviewedDigest: DIGEST })));
  });

  it("refused as missing on a grant asks for the review again", async () => {
    mocks.grant.mockRejectedValueOnce(new ConnectError("review first", Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_review_required" }));
    renderIn(<GrantWorkflowDialog open onClose={() => {}} connection={connection} connectionName="Attio" allowedHosts={["api.attio.com"]} memberName={() => undefined} />);
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: "Enrich new leads" })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "wfd-1");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
    await userEvent.click(within(dialog).getByRole("button", { name: "Grant" }));
    expect(await within(dialog).findByTestId("grant-changed")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Grant" })).toBeDisabled();
  });

  async function pickAccountWorkflow() {
    renderIn(<GrantWorkflowDialog open onClose={() => {}} connection={connection} connectionName="Attio" allowedHosts={["api.attio.com"]} memberName={() => undefined} />);
    const dialog = await screen.findByRole("dialog", { name: "Grant Attio to a workflow" });
    const picker = within(dialog).getByLabelText("Saved workflow");
    await waitFor(() => expect(within(picker).getByRole("option", { name: /^Enrich new leads/ })).toBeInTheDocument());
    await userEvent.selectOptions(picker, "wfd-1");
    return dialog;
  }
  const previewedWith = (projectId: string) => expect.objectContaining({ workflow: expect.objectContaining({ workflowId: "wfd-1", projectId }) });

  it("asks no project of an account workflow that runs no others, and previews and grants it with none", async () => {
    const dialog = await pickAccountWorkflow();
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Review" })).toBeEnabled());
    expect(within(dialog).queryByLabelText("Runs in project")).toBeNull();
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    await within(dialog).findByTestId("digest-review");
    expect(within(dialog).queryByTestId("grant-run-project")).toBeNull();
    expect(mocks.preview).not.toHaveBeenCalledWith(previewedWith("p1"));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
    await userEvent.click(within(dialog).getByRole("button", { name: "Grant" }));
    await waitFor(() => expect(mocks.grant).toHaveBeenCalledWith(expect.objectContaining({ reviewedDigest: DIGEST, workflow: expect.objectContaining({ workflowId: "wfd-1", projectId: "" }) })));
  });

  // With no project, saved workflows are listed only as shared ones (ListWorkflows needs a project).
  const sharedEnrich = { id: "wfd-1", name: "Enrich new leads", slug: "enrich", userId: "u-maya", orgId: "org-acme" };

  it("lets an admin with no project grant a workflow that runs no others", async () => {
    mocks.projects = [];
    mocks.currentProjectId = null;
    mocks.shared = [sharedEnrich];
    const dialog = await pickAccountWorkflow();
    expect(within(dialog).getByTestId("grant-no-project-list")).toBeInTheDocument();
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Review" })).toBeEnabled());
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
  });

  it("asks and requires the project an account workflow runs in when it runs others, starting at the open one", async () => {
    // With no project its sub-workflows are not fixed; with one, they are.
    mocks.preview.mockImplementation((req: { workflow?: { projectId?: string } }) =>
      req.workflow?.projectId ? previewOf() : { ...previewOf(), definitionDigest: "", digestUnavailableReason: "unfrozen_catalog" },
    );
    const dialog = await pickAccountWorkflow();
    const runsIn = await within(dialog).findByLabelText("Runs in project");
    expect(runsIn).toHaveValue("p1");
    await userEvent.selectOptions(runsIn, "");
    expect(within(dialog).getByRole("button", { name: "Review" })).toBeDisabled();
    await userEvent.selectOptions(runsIn, "p1");
    await userEvent.click(within(dialog).getByRole("button", { name: "Review" }));
    expect(await within(dialog).findByTestId("grant-run-project")).toHaveTextContent("Sub-workflows resolved from project shop");
    await waitFor(() => expect(mocks.preview).toHaveBeenCalledWith(previewedWith("p1")));
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Grant" })).toBeEnabled());
  });

  it("asks the project of a workflow whose preview shows a sub-workflow, and says so when there is none to pick", async () => {
    mocks.projects = [];
    mocks.currentProjectId = null;
    mocks.shared = [sharedEnrich];
    mocks.preview.mockResolvedValue({ ...previewOf(), references: [...previewOf().references, { workflowRef: "", nodeId: "upsert", nodeKind: "workflow", urlHosts: [], line: 9 }] });
    const dialog = await pickAccountWorkflow();
    await within(dialog).findByLabelText("Runs in project");
    expect(within(dialog).getByTestId("grant-run-project-hint")).toHaveTextContent("Create a project to grant it.");
    expect(within(dialog).getByRole("button", { name: "Review" })).toBeDisabled();
  });

  it("escapes a workflow's name in the Activity's For column", async () => {
    setTransport(
      mockTransport({
        "ConnectionService.ListConnectionEvents": () => ({
          events: [
            {
              id: BigInt(1), connectionId: "conn-attio", kind: "sent", outcome: "sent", host: "api.attio.com", method: "POST", httpStatus: 200, at: "2026-12-09T21:00:00Z",
              principal: { source: 1, workflowId: "wfd-1", definitionDigest: DIGEST, displayName: "Enrich\u202Eexe.sdael" },
            },
          ],
        }),
      }),
    );
    renderIn(<ConnectionActivityTab connection={connection} connectionName="Attio" canAdminister personName={() => undefined} />);
    const table = await screen.findByRole("table", { name: "Activity of Attio" });
    await waitFor(() => expect(table).toHaveTextContent("Enrich<U+202E>exe.sdael"));
    expect(screen.getByRole("list", { name: "Activity of Attio" })).toHaveTextContent("For Enrich<U+202E>exe.sdael");
  });

  it("shows a private workflow's refusal as the server wrote it", async () => {
    const message = "it runs a private workflow of its owner; share it, or run the workflow so it files an access request";
    mocks.preview.mockRejectedValue(new ConnectError(message, Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_workflow_not_readable" }));
    const dialog = await approveDialog(request());
    expect(await within(dialog).findByTestId("digest-error")).toHaveTextContent(new RegExp(`^${message}$`));
  });
});
