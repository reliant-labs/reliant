// Copyright (c) 2026 Reliant Labs

import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ConfirmationAddressStatus } from "@/gen/controlplane/services/user/v1/user_pb";

import { ConfirmationAddressSection } from "../ConfirmationAddressSection";

type Callbacks = { onSuccess?: (res: unknown) => void; onError?: (err: unknown) => void };

const mocks = vi.hoisted(() => ({
  address: { isLoading: false, error: null as unknown, data: undefined as unknown },
  begin: vi.fn(),
  complete: vi.fn(),
  cancel: vi.fn(),
}));

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
}));
vi.mock("@/hooks/controlplane/user-service-hooks_gen", () => ({
  userServiceKeys: { getConfirmationAddress: { all: ["confirmation"] } },
  useGetConfirmationAddress: () => mocks.address,
  useBeginConfirmationAddressChange: () => ({ mutate: mocks.begin, isPending: false }),
  useCompleteConfirmationAddressChange: () => ({ mutate: mocks.complete, isPending: false }),
  useCancelConfirmationAddressChange: () => ({ mutate: mocks.cancel, isPending: false }),
}));

function withStatus(status: ConfirmationAddressStatus, extra: Record<string, unknown> = {}) {
  mocks.address = {
    isLoading: false,
    error: null,
    data: { status, address: "", confirmFrom: "", pendingTo: "", enforced: false, ...extra },
  };
}

describe("ConfirmationAddressSection", () => {
  beforeEach(() => {
    mocks.begin.mockReset();
    mocks.complete.mockReset();
    mocks.cancel.mockReset();
  });

  it("shows the confirmed address and lets the person change it with two codes", () => {
    withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com", confirmFrom: "m***@example.com" });
    render(<ConfirmationAddressSection />);
    expect(screen.getByTestId("confirmation-address-summary").textContent).toContain("m***@example.com");

    fireEvent.click(screen.getByRole("button", { name: "Change" }));
    fireEvent.change(screen.getByLabelText("New security code address"), { target: { value: "new@example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "Send codes" }));
    expect(mocks.begin).toHaveBeenCalledWith({ newAddress: "new@example.com" }, expect.anything());

    const begun = mocks.begin.mock.calls[0][1] as Callbacks;
    begun.onSuccess?.({ fromSentTo: "m***@example.com", toSentTo: "n***@example.com", oneCode: false });
  });

  it("asks for both codes, then confirms", () => {
    withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com" });
    mocks.begin.mockImplementation((_req, cb: Callbacks) =>
      cb.onSuccess?.({ fromSentTo: "m***@example.com", toSentTo: "n***@example.com", oneCode: false }),
    );
    render(<ConfirmationAddressSection />);
    fireEvent.click(screen.getByRole("button", { name: "Change" }));
    fireEvent.change(screen.getByLabelText("New security code address"), { target: { value: "new@example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "Send codes" }));

    fireEvent.change(screen.getByLabelText("Code sent to m***@example.com"), { target: { value: "AAAAA22222" } });
    fireEvent.change(screen.getByLabelText("Code sent to n***@example.com"), { target: { value: "BBBBB33333" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect(mocks.complete).toHaveBeenCalledWith({ fromCode: "AAAAA22222", toCode: "BBBBB33333" }, expect.anything());
  });

  it("confirms the sign-in address with one code when none is confirmed yet", () => {
    withStatus(ConfirmationAddressStatus.UNCONFIRMED, { confirmFrom: "m***@example.com" });
    mocks.begin.mockImplementation((_req, cb: Callbacks) =>
      cb.onSuccess?.({ fromSentTo: "m***@example.com", toSentTo: "m***@example.com", oneCode: true }),
    );
    render(<ConfirmationAddressSection signInEmail="me@example.com" />);
    fireEvent.click(screen.getByRole("button", { name: "Confirm this address" }));
    expect(mocks.begin).toHaveBeenCalledWith({ newAddress: "me@example.com" }, expect.anything());
    expect(screen.queryByLabelText("Code sent to m***@example.com")).not.toBeNull();
    fireEvent.change(screen.getByLabelText("Code sent to m***@example.com"), { target: { value: "AAAAA22222" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect(mocks.complete).toHaveBeenCalledWith({ fromCode: "AAAAA22222", toCode: "" }, expect.anything());
  });

  it("offers to cancel a waiting request", () => {
    withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com", pendingTo: "n***@example.com" });
    render(<ConfirmationAddressSection />);
    fireEvent.click(screen.getByRole("button", { name: "Cancel request" }));
    expect(mocks.cancel).toHaveBeenCalled();
  });

  it("points to support when the address cannot be set here", () => {
    withStatus(ConfirmationAddressStatus.UNAVAILABLE);
    render(<ConfirmationAddressSection />);
    expect(screen.getByRole("link", { name: "support@reliantlabs.io" })).not.toBeNull();
    expect(screen.queryByRole("button", { name: /Change|Use another address/ })).toBeNull();
  });

  it("names where the code goes when the address must be confirmed", () => {
    withStatus(ConfirmationAddressStatus.NEEDS_CONFIRMATION, { confirmFrom: "o***@example.com" });
    render(<ConfirmationAddressSection />);
    expect(screen.getByTestId("confirmation-address-summary").textContent).toContain("o***@example.com");
    expect(screen.getByRole("button", { name: "Use another address" })).not.toBeNull();
  });
});
