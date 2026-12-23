// Copyright (c) 2026 Reliant Labs

import { act, fireEvent, render, screen } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ConfirmationAddressStatus } from "@/gen/controlplane/services/user/v1/user_pb";

import { ConfirmationAddressSection } from "../ConfirmationAddressSection";

type Callbacks = { onSuccess?: (res: unknown) => void; onError?: (err: unknown) => unknown };

interface AddressQuery {
  isLoading: boolean;
  isFetching: boolean;
  error: unknown;
  data: unknown;
  dataUpdatedAt: number;
  refetch: ReturnType<typeof vi.fn>;
}

const mocks = vi.hoisted(() => ({
  address: {} as AddressQuery,
  begin: vi.fn(),
  complete: vi.fn(),
  cancel: vi.fn(),
}));

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQueryClient: () => ({ invalidateQueries: vi.fn(async () => {}) }),
}));
vi.mock("@/hooks/controlplane/user-service-hooks_gen", () => ({
  userServiceKeys: { getConfirmationAddress: { all: ["confirmation"] } },
  useGetConfirmationAddress: () => mocks.address,
  useBeginConfirmationAddressChange: () => ({ mutate: mocks.begin, isPending: false }),
  useCompleteConfirmationAddressChange: () => ({ mutate: mocks.complete, isPending: false }),
  useCancelConfirmationAddressChange: () => ({ mutate: mocks.cancel, isPending: false }),
}));

const SIGN_IN = "me@example.com";
const later = (ms: number) => ({ seconds: BigInt(Math.floor((Date.now() + ms) / 1000)), nanos: 0 });

function state(status: ConfirmationAddressStatus, extra: Record<string, unknown> = {}) {
  return { status, address: "", confirmFrom: "", pendingTo: "", pendingOneCode: false, ...extra };
}

function withStatus(status: ConfirmationAddressStatus, extra: Record<string, unknown> = {}) {
  mocks.address = {
    isLoading: false,
    isFetching: false,
    error: null,
    data: state(status, extra),
    dataUpdatedAt: 1,
    refetch: vi.fn(async () => ({ data: mocks.address.data, error: null })),
  };
}

/** The server's state on the next read (refetch). */
function nextRead(data: unknown, error: unknown = null) {
  mocks.address.refetch = vi.fn(async () => ({ data, error }));
}

function reasoned(reason: string, code: Code): ConnectError {
  return new ConnectError("refused", code, new Headers({ "x-forge-error-reason": reason }));
}

function failWith(fn: ReturnType<typeof vi.fn>, err: unknown) {
  fn.mockImplementation((_req, cb: Callbacks) => void cb.onError?.(err));
}

const summary = () => screen.getByTestId("confirmation-address-summary").textContent ?? "";
const delivery = () => screen.getByTestId("confirmation-address-delivery").textContent ?? "";

describe("ConfirmationAddressSection", () => {
  beforeEach(() => {
    mocks.begin.mockReset();
    mocks.complete.mockReset();
    mocks.cancel.mockReset();
  });

  describe("where codes go today", () => {
    it("a saved address is shown as saved, and codes are said to go to the sign-in address", () => {
      withStatus(ConfirmationAddressStatus.SET, { address: "s***@saved.test", confirmFrom: "s***@saved.test" });
      render(<ConfirmationAddressSection signInEmail={SIGN_IN} />);
      expect(summary()).toContain("Saved address: s***@saved.test");
      expect(delivery()).toBe(`Security codes are sent to your sign-in address, ${SIGN_IN}.`);
      // Nothing on the section says a code goes to the saved address.
      expect(screen.getByTestId("confirmation-address-section").textContent).not.toMatch(/sent to s\*\*\*@saved\.test/);
    });

    it("without a known sign-in address it still names the sign-in address", () => {
      withStatus(ConfirmationAddressStatus.SET, { address: "s***@saved.test" });
      render(<ConfirmationAddressSection />);
      expect(delivery()).toBe("Security codes are sent to your sign-in address.");
    });
  });

  describe("loading, unreadable, empty and unavailable", () => {
    it("shows that it is loading", () => {
      withStatus(ConfirmationAddressStatus.SET);
      mocks.address.isLoading = true;
      mocks.address.data = undefined;
      render(<ConfirmationAddressSection />);
      expect(screen.getByTestId("confirmation-address-loading")).not.toBeNull();
    });

    it("an unreadable address can be read again", () => {
      withStatus(ConfirmationAddressStatus.SET);
      mocks.address.error = new ConnectError("down", Code.Unavailable);
      mocks.address.data = undefined;
      render(<ConfirmationAddressSection />);
      expect(screen.getByTestId("confirmation-address-unreadable")).not.toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      expect(mocks.address.refetch).toHaveBeenCalled();
    });

    it("is not shown where the feature is off", () => {
      withStatus(ConfirmationAddressStatus.SET);
      mocks.address.error = reasoned("confirmation_address_not_available", Code.FailedPrecondition);
      mocks.address.data = undefined;
      const { container } = render(<ConfirmationAddressSection />);
      expect(container.textContent).toBe("");
    });

    it("tells a caller that is not a person signed in to the web app to sign in there", () => {
      withStatus(ConfirmationAddressStatus.SET);
      mocks.address.error = reasoned("confirmation_address_person_only", Code.PermissionDenied);
      mocks.address.data = undefined;
      render(<ConfirmationAddressSection />);
      expect(screen.getByTestId("confirmation-address-person-only").textContent).toContain("Sign in to the Reliant web app");
      expect(screen.queryByRole("button")).toBeNull();
    });

    it("with nothing saved, offers the sign-in address (one code) or another", () => {
      withStatus(ConfirmationAddressStatus.UNCONFIRMED, { confirmFrom: "m***@example.com" });
      mocks.begin.mockImplementation((_req, cb: Callbacks) =>
        cb.onSuccess?.({ fromSentTo: "m***@example.com", toSentTo: "m***@example.com", oneCode: true, expiresAt: later(600_000) }),
      );
      render(<ConfirmationAddressSection signInEmail={SIGN_IN} />);
      expect(summary()).toContain("No security code address is saved yet");
      expect(screen.getByRole("button", { name: "Use another address" })).not.toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Verify my sign-in address" }));
      expect(mocks.begin).toHaveBeenCalledWith({ newAddress: SIGN_IN }, expect.anything());
      fireEvent.change(screen.getByLabelText("Code sent to m***@example.com"), { target: { value: "AAAAA22222" } });
      fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
      expect(mocks.complete).toHaveBeenCalledWith({ fromCode: "AAAAA22222", toCode: "" }, expect.anything());
    });

    it("points to support when there is no address to verify from, and offers no change", () => {
      withStatus(ConfirmationAddressStatus.UNAVAILABLE);
      render(<ConfirmationAddressSection />);
      expect(screen.getByRole("link", { name: "support@reliantlabs.io" })).not.toBeNull();
      expect(screen.queryByRole("button", { name: /Change|Use another address/ })).toBeNull();
      // No address on the account: it does not say where codes go.
      expect(screen.queryByTestId("confirmation-address-delivery")).toBeNull();
    });

    it("names where the code goes when an address must be verified", () => {
      withStatus(ConfirmationAddressStatus.NEEDS_CONFIRMATION, { confirmFrom: "o***@example.com" });
      render(<ConfirmationAddressSection />);
      expect(summary()).toContain("o***@example.com");
    });
  });

  describe("changing it", () => {
    it("asks for both codes, told apart as current and new even when their masks are the same", () => {
      withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com" });
      mocks.begin.mockImplementation((_req, cb: Callbacks) =>
        cb.onSuccess?.({ fromSentTo: "m***@example.com", toSentTo: "m***@example.com", oneCode: false, expiresAt: later(600_000) }),
      );
      render(<ConfirmationAddressSection />);
      fireEvent.click(screen.getByRole("button", { name: "Change" }));
      fireEvent.change(screen.getByLabelText("New security code address"), { target: { value: "mo@example.com" } });
      fireEvent.click(screen.getByRole("button", { name: "Send codes" }));
      expect(mocks.begin).toHaveBeenCalledWith({ newAddress: "mo@example.com" }, expect.anything());

      fireEvent.change(screen.getByLabelText("Code sent to your current address, m***@example.com"), { target: { value: "AAAAA22222" } });
      fireEvent.change(screen.getByLabelText("Code sent to the new address, m***@example.com"), { target: { value: "BBBBB33333" } });
      fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
      expect(mocks.complete).toHaveBeenCalledWith({ fromCode: "AAAAA22222", toCode: "BBBBB33333" }, expect.anything());
    });

    it("a request open after a reload can still be completed or cancelled", () => {
      withStatus(ConfirmationAddressStatus.SET, {
        address: "m***@example.com",
        confirmFrom: "m***@example.com",
        pendingTo: "n***@example.com",
        pendingExpiresAt: later(300_000),
      });
      render(<ConfirmationAddressSection />);
      fireEvent.change(screen.getByLabelText("Code sent to your current address, m***@example.com"), { target: { value: "AAAAA22222" } });
      fireEvent.change(screen.getByLabelText("Code sent to the new address, n***@example.com"), { target: { value: "BBBBB33333" } });
      fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
      expect(mocks.complete).toHaveBeenCalledWith({ fromCode: "AAAAA22222", toCode: "BBBBB33333" }, expect.anything());
      fireEvent.click(screen.getByRole("button", { name: "Cancel request" }));
      expect(mocks.cancel).toHaveBeenCalled();
    });

    it("an expired request says so and offers to start again", () => {
      withStatus(ConfirmationAddressStatus.SET, {
        address: "m***@example.com",
        confirmFrom: "m***@example.com",
        pendingTo: "n***@example.com",
        pendingExpiresAt: later(-1_000),
      });
      render(<ConfirmationAddressSection />);
      expect(screen.getByTestId("confirmation-address-expired").textContent).toContain("These codes have expired");
      fireEvent.click(screen.getByRole("button", { name: "Start again" }));
      expect(screen.getByLabelText("New security code address")).not.toBeNull();
    });

    it("a request becomes expired while it is shown", () => {
      vi.useFakeTimers();
      try {
        withStatus(ConfirmationAddressStatus.SET, {
          address: "m***@example.com",
          confirmFrom: "m***@example.com",
          pendingTo: "n***@example.com",
          pendingExpiresAt: later(60_000),
        });
        render(<ConfirmationAddressSection />);
        expect(screen.queryByTestId("confirmation-address-expired")).toBeNull();
        act(() => {
          vi.advanceTimersByTime(61_000);
        });
        expect(screen.getByTestId("confirmation-address-expired")).not.toBeNull();
      } finally {
        vi.useRealTimers();
      }
    });

    it("a wrong code, with the request still open, asks to check the codes", async () => {
      withStatus(ConfirmationAddressStatus.SET, { confirmFrom: "m***@example.com", pendingTo: "n***@example.com", pendingExpiresAt: later(300_000) });
      failWith(mocks.complete, reasoned("confirmation_code_invalid", Code.PermissionDenied));
      render(<ConfirmationAddressSection />);
      fireEvent.change(screen.getByLabelText(/current address/), { target: { value: "AAAAA22222" } });
      fireEvent.change(screen.getByLabelText(/new address/), { target: { value: "BBBBB33333" } });
      fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
      expect((await screen.findByTestId("confirmation-address-notice")).textContent).toContain("Check both codes");
    });

    it("a request that ended (too many wrong codes, expired or replaced) says to start again", async () => {
      withStatus(ConfirmationAddressStatus.SET, { confirmFrom: "m***@example.com", pendingTo: "n***@example.com", pendingExpiresAt: later(300_000) });
      failWith(mocks.complete, reasoned("confirmation_code_invalid", Code.PermissionDenied));
      nextRead(state(ConfirmationAddressStatus.SET, { address: "m***@example.com" }));
      render(<ConfirmationAddressSection />);
      fireEvent.change(screen.getByLabelText(/current address/), { target: { value: "AAAAA22222" } });
      fireEvent.change(screen.getByLabelText(/new address/), { target: { value: "BBBBB33333" } });
      fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
      expect((await screen.findByTestId("confirmation-address-notice")).textContent).toContain("too many wrong codes");
    });
  });

  describe("codes that could not all be sent", () => {
    const sendTo = () => {
      fireEvent.click(screen.getByRole("button", { name: "Change" }));
      fireEvent.change(screen.getByLabelText("New security code address"), { target: { value: "n@example.com" } });
      fireEvent.click(screen.getByRole("button", { name: "Send codes" }));
    };

    it("says withdrawn only when the server shows no request open", async () => {
      withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com" });
      failWith(mocks.begin, new ConnectError("not sent", Code.Unavailable));
      nextRead(state(ConfirmationAddressStatus.SET, { address: "m***@example.com" }));
      render(<ConfirmationAddressSection />);
      sendTo();
      expect((await screen.findByTestId("confirmation-address-notice")).textContent).toContain("the request was withdrawn");
    });

    it("says a request may still be open when the server still shows one", async () => {
      withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com" });
      failWith(mocks.begin, new ConnectError("not sent", Code.Unavailable));
      nextRead(state(ConfirmationAddressStatus.SET, { address: "m***@example.com", pendingTo: "n***@example.com" }));
      render(<ConfirmationAddressSection />);
      sendTo();
      const text = (await screen.findByTestId("confirmation-address-notice")).textContent ?? "";
      expect(text).toContain("a request may still be open");
      expect(text).not.toContain("withdrawn");
    });

    it("says a request may still be open when the state cannot be read", async () => {
      withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com" });
      failWith(mocks.begin, new ConnectError("not sent", Code.Unavailable));
      nextRead(undefined, new ConnectError("down", Code.Unavailable));
      render(<ConfirmationAddressSection />);
      sendTo();
      const text = (await screen.findByTestId("confirmation-address-notice")).textContent ?? "";
      expect(text).toContain("a request may still be open");
      expect(text).not.toContain("withdrawn");
    });
  });

  describe("other refusals", () => {
    const cases: [string, unknown, string][] = [
      ["too soon", new ConnectError("soon", Code.ResourceExhausted), "Wait a minute"],
      ["no address to verify from", reasoned("confirmation_address_no_address", Code.FailedPrecondition), "support@reliantlabs.io"],
      ["the address on record moved", reasoned("confirmation_address_moved", Code.Aborted), "changed while this was open"],
      ["not a person in the web app", reasoned("confirmation_address_person_only", Code.PermissionDenied), "Sign in to the Reliant web app"],
      ["not available", reasoned("confirmation_address_not_available", Code.FailedPrecondition), "not available right now"],
      ["a bad address", new ConnectError("bad", Code.InvalidArgument), "Enter one email address"],
    ];
    it.each(cases)("%s", async (_name, err, want) => {
      withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com" });
      failWith(mocks.begin, err);
      render(<ConfirmationAddressSection />);
      fireEvent.click(screen.getByRole("button", { name: "Change" }));
      fireEvent.change(screen.getByLabelText("New security code address"), { target: { value: "n@example.com" } });
      fireEvent.click(screen.getByRole("button", { name: "Send codes" }));
      expect((await screen.findByTestId("confirmation-address-notice")).textContent).toContain(want);
    });
  });

  it("a request this tab sent that ended elsewhere is no longer shown as open", async () => {
    withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com" });
    mocks.begin.mockImplementation((_req, cb: Callbacks) =>
      cb.onSuccess?.({ fromSentTo: "m***@example.com", toSentTo: "n***@example.com", oneCode: false, expiresAt: later(600_000) }),
    );
    const { rerender } = render(<ConfirmationAddressSection />);
    fireEvent.click(screen.getByRole("button", { name: "Change" }));
    fireEvent.change(screen.getByLabelText("New security code address"), { target: { value: "n@example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "Send codes" }));
    expect(screen.getByTestId("confirmation-address-codes")).not.toBeNull();

    // A read that may have started before the send says nothing.
    mocks.address = { ...mocks.address, data: state(ConfirmationAddressStatus.SET, { address: "m***@example.com" }), dataUpdatedAt: Date.now() + 1 };
    rerender(<ConfirmationAddressSection />);
    expect(screen.getByTestId("confirmation-address-codes")).not.toBeNull();

    // After the send's own read came back, another tab cancelled it: a newer
    // read has none open.
    await act(async () => {});
    mocks.address = { ...mocks.address, dataUpdatedAt: Date.now() + 60_000 };
    rerender(<ConfirmationAddressSection />);
    expect(screen.queryByTestId("confirmation-address-codes")).toBeNull();
    expect(screen.queryByLabelText("New security code address")).toBeNull();
    expect(screen.getByTestId("confirmation-address-notice").textContent).toContain("no longer open");
  });

  it("a different account in the tab starts clean", () => {
    withStatus(ConfirmationAddressStatus.SET, { address: "m***@example.com" });
    mocks.begin.mockImplementation((_req, cb: Callbacks) =>
      cb.onSuccess?.({ fromSentTo: "m***@example.com", toSentTo: "n***@example.com", oneCode: false, expiresAt: later(600_000) }),
    );
    const { rerender } = render(<ConfirmationAddressSection signInEmail="a@example.com" />);
    fireEvent.click(screen.getByRole("button", { name: "Change" }));
    fireEvent.change(screen.getByLabelText("New security code address"), { target: { value: "n@example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "Send codes" }));
    expect(screen.getByTestId("confirmation-address-codes")).not.toBeNull();
    rerender(<ConfirmationAddressSection signInEmail="b@example.com" />);
    expect(screen.queryByTestId("confirmation-address-codes")).toBeNull();
  });
});
