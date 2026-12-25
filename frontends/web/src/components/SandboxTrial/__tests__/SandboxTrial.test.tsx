/**
 * The trial on the billing screens, and which wallet its credit is in.
 */
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, renderHook, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  BillingService,
  SandboxTrialState,
  SandboxTrialStatusSchema,
  type SandboxTrialStatus,
} from "@/gen/controlplane/services/billing/v1/billing_pb";
import { setTransport } from "@/lib/connect";

vi.mock("@/services/controlPlane/capabilities", () => ({ capabilities: { billing: true } }));
const org = vi.hoisted(() => ({ activeOrgId: "home", defaultOrgId: "home" }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => org }));

import { TrialStatusCard } from "../TrialStatusCard";
import { useTrialCredit } from "../useSandboxTrial";

type StatusInit = Partial<Omit<SandboxTrialStatus, "$typeName">>;

const ACTIVE: StatusInit = {
  state: SandboxTrialState.ACTIVE,
  minutesRemaining: 90n,
  endsAt: timestampFromDate(new Date("2027-01-05T12:00:00Z")),
  filesDeletedAt: timestampFromDate(new Date("2027-01-08T12:00:00Z")),
  aiCreditCents: 300n,
};

const statusRpc = vi.fn<() => StatusInit>();
let restore: () => void;

beforeEach(() => {
  org.activeOrgId = "home";
  statusRpc.mockReset().mockReturnValue(ACTIVE);
  restore = setTransport(
    createRouterTransport(({ service }) => {
      service(BillingService, {
        getSandboxTrialStatus: () => ({ status: create(SandboxTrialStatusSchema, statusRpc()) }),
      });
    }),
  );
});
afterEach(() => restore());

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={new QueryClient()}>{children}</QueryClientProvider>;
}

describe("TrialStatusCard", () => {
  it("shows the hours left, the end date and the files estimate", async () => {
    render(<TrialStatusCard />, { wrapper });

    const card = await screen.findByTestId("trial-status-card");
    expect(card).toHaveTextContent("1.5 hours left. Ends Jan 5.");
    expect(card).toHaveTextContent("around Jan 8, or sooner if your hours run out first");
  });

  it("is absent on another org's billing", async () => {
    org.activeOrgId = "team";
    const { container } = render(<TrialStatusCard />, { wrapper });

    await waitFor(() => expect(statusRpc).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });

  it.each([
    ["no trial is live", () => ({ state: SandboxTrialState.AVAILABLE })],
    ["the rpc is missing", () => { throw new ConnectError("no", Code.Unimplemented); }],
  ] as const)("is absent when %s", async (_, answer) => {
    statusRpc.mockImplementation(answer);
    const { container } = render(<TrialStatusCard />, { wrapper });

    await waitFor(() => expect(statusRpc).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });
});

describe("useTrialCredit", () => {
  it("is the grant in the person's own org, and nothing in another", async () => {
    const own = renderHook(() => useTrialCredit(), { wrapper });
    await waitFor(() => expect(own.result.current.creditCents).toBe(300));

    org.activeOrgId = "team";
    const other = renderHook(() => useTrialCredit(), { wrapper });
    await waitFor(() => expect(other.result.current.loading).toBe(false));
    expect(other.result.current.creditCents).toBe(0);
  });

  it("asks nothing when not needed", () => {
    renderHook(() => useTrialCredit({ enabled: false }), { wrapper });
    expect(statusRpc).not.toHaveBeenCalled();
  });
});
