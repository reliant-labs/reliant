import { create } from "@bufbuild/protobuf";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ApprovalSchema, ApprovalStatus } from "@/gen/reliant/v1/approval_pb";

import { ApprovalDecidedBy } from "../ApprovalDecidedBy";

vi.mock("@/lib/auth/use-auth", () => ({ useAuthUserId: () => "me" }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ active: { id: "org-1" } }) }));
vi.mock("@/services/controlPlane/members", () => ({ orgMembershipAvailable: true }));
vi.mock("@/components/Settings/cloud/orgUsage/useMemberNames", () => ({
  useMemberNames: (orgId: string) => ({ names: new Map(orgId === "org-1" ? [["u-ada", "Ada"]] : []), state: "complete" }),
}));

const approval = (status: ApprovalStatus, decidedBy?: string) => create(ApprovalSchema, { id: "a-1", status, decidedBy });

describe("ApprovalDecidedBy", () => {
  it("names another person who approved or denied, by their roster name", () => {
    const { rerender } = render(<ApprovalDecidedBy approval={approval(ApprovalStatus.APPROVED, "u-ada")} />);
    expect(screen.getByTestId("approval-decided-by").textContent).toBe("Approved by Ada");
    rerender(<ApprovalDecidedBy approval={approval(ApprovalStatus.DENIED, "u-ada")} />);
    expect(screen.getByTestId("approval-decided-by").textContent).toBe("Denied by Ada");
  });

  it("says another person, with the id as a tooltip, for a decider not on the roster", () => {
    render(<ApprovalDecidedBy approval={approval(ApprovalStatus.APPROVED, "u-gone")} />);
    const line = screen.getByTestId("approval-decided-by");
    expect(line.textContent).toBe("Approved by another person");
    expect(line.getAttribute("title")).toBe("u-gone");
  });

  it("says nothing for the viewer's own decision, a pending or expired one, or one with no decider", () => {
    for (const a of [
      approval(ApprovalStatus.APPROVED, "me"),
      approval(ApprovalStatus.PENDING, "u-ada"),
      approval(ApprovalStatus.EXPIRED, "u-ada"),
      approval(ApprovalStatus.APPROVED),
      undefined,
    ]) {
      const { container, unmount } = render(<ApprovalDecidedBy approval={a} />);
      expect(container.textContent).toBe("");
      unmount();
    }
  });
});
