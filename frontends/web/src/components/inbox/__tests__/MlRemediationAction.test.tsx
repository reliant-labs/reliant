import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { InboxMlRemediationSchema } from "@/gen/reliant/v1/inbox_pb";
import { resetSessionOwnerForTests, setSessionOwner } from "@/lib/auth/sessionOwner";
import { commandContext, MlRemediationAction, mlRemediationDetail, mlRemediationSubject } from "../MlRemediationAction";

const api = vi.hoisted(() => ({ approve: vi.fn(), decline: vi.fn(), remove: vi.fn() }));
vi.mock("@/services/controlPlane/ml/remediationApi", () => ({
  approveMlRemediation: api.approve,
  declineMlRemediation: api.decline,
}));
vi.mock("@/hooks/inbox-queries", async (original) => ({
  ...(await original<object>()),
  removeInboxItems: api.remove,
}));
const flag = vi.hoisted(() => ({ on: false }));
vi.mock("@/lib/orgRoutesFlag", async (orig) => ({ ...(await orig<object>()), orgLinksEnabled: () => flag.on }));

const now = Date.parse("2026-11-20T08:10:00Z");
const proposal = (over: { mode?: string; action?: string; rule?: string; reason?: string } = {}) =>
  create(InboxMlRemediationSchema, {
    orgId: "acme",
    actionId: "act-1",
    clusterId: "gpu-east",
    env: "prod",
    rule: "gpu_error",
    action: "cordon_node",
    subjectKind: "Node",
    subjectName: "gpu-node-7",
    runName: "llama-ft",
    runNamespace: "research",
    findingId: "f-1",
    reason: "Xid 79 on gpu-node-7",
    expiresAt: "2026-11-20T08:30:00Z",
    state: "proposed",
    mode: "recommend",
    ...over,
  });

function renderAction(item = proposal()) {
  const client = new QueryClient();
  return render(
    <QueryClientProvider client={client}>
      <MlRemediationAction itemId="ml_remediation:acme:act-1" proposal={item} />
    </QueryClientProvider>,
  );
}

describe("ML remediation row text", () => {
  it("names the action, the cluster, node, run and rule", () => {
    expect(mlRemediationSubject(proposal())).toBe("Cordon node gpu-node-7");
    expect(mlRemediationDetail(proposal(), now)).toBe(
      "GPU error · cluster gpu-east (prod) · node gpu-node-7 · run research/llama-ft · expires in 20 minutes",
    );
  });

  it("reads a command's --context in either spelling", () => {
    expect(commandContext("kubectl --context prod-east cordon gpu-node-7")).toBe("prod-east");
    expect(commandContext("kubectl --context=prod-east cordon gpu-node-7")).toBe("prod-east");
    expect(commandContext("kubectl cordon gpu-node-7")).toBe("");
  });
});

describe("MlRemediationAction", () => {
  beforeEach(() => {
    resetSessionOwnerForTests();
    setSessionOwner("user-a");
    api.approve.mockReset();
    api.decline.mockReset();
    api.remove.mockReset();
  });

  it("links to the finding in ML Recommendations", () => {
    renderAction();
    const link = screen.getByRole("link", { name: "View finding" });
    expect(link.getAttribute("href")).toMatch(/\/ml\/recommendations\?sel=f-1$/);
  });

  it("approves, then shows each command with its context and a copy button, and runs nothing", async () => {
    api.approve.mockResolvedValue({
      commands: ["kubectl --context prod-east cordon gpu-node-7", "kubectl --context=prod-east -n research delete pod llama-ft-0"],
    });
    renderAction();
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    expect(api.approve).toHaveBeenCalledWith("acme", "act-1");
    await screen.findByTestId("ml-remediation-commands");
    expect(screen.getByText(/Nothing runs in your cluster in recommend mode/)).toBeTruthy();
    expect(screen.getByText("kubectl --context prod-east cordon gpu-node-7")).toBeTruthy();
    expect(screen.getAllByText("In context prod-east")).toHaveLength(2);
    expect(screen.getByTestId("ml-remediation-copy-0")).toBeTruthy();
    expect(screen.getByTestId("ml-remediation-copy-1")).toBeTruthy();
    expect(api.remove).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Done" }));
    expect(api.remove).toHaveBeenCalledWith(["ml_remediation:acme:act-1"], expect.anything());
  });

  it.each([
    ["act", /the cluster's executor can carry this out in your cluster/, /executor can carry this out now, unless its policy allows no actions or it is halted/],
    ["", /isn't known whether approving runs something/, /isn't known whether something now runs/],
    ["later", /isn't known whether approving runs something/, /isn't known whether something now runs/],
  ])("in mode %j never says that nothing runs, nor that something will", async (mode, before, after) => {
    api.approve.mockResolvedValue({ commands: [] });
    renderAction(proposal({ mode, action: "rewind", rule: "loss_spike", reason: "No commands are shown for a rewind." }));
    expect(screen.getByText("No commands are shown for a rewind.")).toBeTruthy();
    expect(screen.getByText(before)).toBeTruthy();
    expect(screen.queryByText(/nothing runs/i)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    expect(await screen.findByText(after)).toBeTruthy();
    expect(screen.getByText("The control plane returned no commands.")).toBeTruthy();
    expect(screen.queryByText(/nothing runs|run these yourself/i)).toBeNull();
  });

  it("asks for a reason before it declines", async () => {
    api.decline.mockResolvedValue(undefined);
    renderAction();
    fireEvent.click(screen.getByRole("button", { name: "Decline…" }));
    const confirm = screen.getByRole("button", { name: "Decline" });
    expect((confirm as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(screen.getByLabelText("Why decline it?"), { target: { value: "  node is already drained  " } });
    fireEvent.click(confirm);
    await waitFor(() => expect(api.decline).toHaveBeenCalledWith("acme", "act-1", "node is already drained"));
    await waitFor(() => expect(api.remove).toHaveBeenCalled());
  });

  it("says when someone else decided it first", async () => {
    api.approve.mockRejectedValue(new ConnectError("action is expired", Code.FailedPrecondition));
    renderAction();
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    expect(await screen.findByText(/Already decided or expired/)).toBeTruthy();
  });

  it("shows any other failure and keeps the decision open", async () => {
    api.approve.mockRejectedValue(new ConnectError("down", Code.Unavailable));
    renderAction();
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    expect((await screen.findByRole("alert")).textContent).toContain("Could not approve");
    expect(screen.getByRole("button", { name: "Approve" })).toBeTruthy();
  });
});

describe("cross-org finding link and badge text", () => {
  it("links into the proposal's own org when it names one", async () => {
    const { mlFindingHref } = await import("../MlRemediationAction");
    flag.on = true;
    try {
      expect(mlFindingHref("f-1", "beta")).toBe("/o/beta/ml/recommendations?sel=f-1");
    } finally {
      flag.on = false;
    }
    expect(mlFindingHref("f-1", "beta")).toMatch(/recommendations\?sel=f-1$/);
  });

  it("names ML proposals in the badge's screen-reader text", async () => {
    const { badgeAnnouncement } = await import("../InboxNavItem");
    expect(badgeAnnouncement(0, true, true)).toBe("ML remediation proposals or other items waiting");
    expect(badgeAnnouncement(0, true, false)).toBe("Automation problems");
    expect(badgeAnnouncement(2, true, true)).toBe("2 items need you");
    expect(badgeAnnouncement(0, false, false)).toBe("");
  });
});
