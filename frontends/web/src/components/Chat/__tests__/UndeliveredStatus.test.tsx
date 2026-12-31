import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

// The "Not delivered" line under a chat member's message the agent never read:
// Send again and Dismiss, and a refusal leaves it there and says why.

const store = vi.hoisted(() => ({ resendUndelivered: vi.fn(), dismissUndelivered: vi.fn() }));
const route = vi.hoisted(() => ({ redirected: false }));
vi.mock("../../../store/chatStore", () => ({ useChatStore: { getState: () => store } }));
vi.mock("../../../store/memberMailbox", () => ({ routeOfResend: () => route }));

import { UndeliveredStatus } from "../UndeliveredStatus";

const show = () => render(<UndeliveredStatus chatId="c1" rowId="u-1" />);
const button = (name: string) => screen.getByRole("button", { name });

beforeEach(() => {
  store.resendUndelivered.mockReset().mockResolvedValue(undefined);
  store.dismissUndelivered.mockReset().mockResolvedValue(undefined);
  route.redirected = false;
});

describe("UndeliveredStatus", () => {
  it("says so, and sends again once however often it is clicked", async () => {
    let done!: () => void;
    store.resendUndelivered.mockReturnValue(new Promise<void>((r) => (done = r)));
    show();
    expect(screen.getByRole("status")).toHaveTextContent("Not delivered");
    fireEvent.click(button("Send again"));
    fireEvent.click(button("Send again"));
    expect(button("Dismiss")).toBeDisabled();
    await act(async () => done());
    expect(store.resendUndelivered).toHaveBeenCalledTimes(1);
    expect(store.resendUndelivered).toHaveBeenCalledWith("c1", "u-1");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says why a send was refused, and can be tried again", async () => {
    store.resendUndelivered.mockRejectedValueOnce(
      new ConnectError("full", Code.ResourceExhausted, new Headers({ "x-forge-error-reason": "reply_queue_full" })),
    );
    show();
    fireEvent.click(button("Send again"));
    expect((await screen.findByRole("alert")).textContent).not.toBe("");
    expect(button("Send again")).toBeEnabled();
    fireEvent.click(button("Send again"));
    await waitFor(() => expect(store.resendUndelivered).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  });

  it("dismisses, and says when that failed", async () => {
    store.dismissUndelivered.mockRejectedValueOnce(new ConnectError("no", Code.Unavailable));
    show();
    fireEvent.click(button("Dismiss"));
    expect(await screen.findByRole("alert")).toHaveTextContent("could not be dismissed");
    expect(store.dismissUndelivered).toHaveBeenCalledWith("c1", "u-1");
    expect(store.resendUndelivered).not.toHaveBeenCalled();
  });

  it("says before the click that it will go to the main conversation, only when it will", () => {
    const { unmount } = show();
    expect(screen.queryByTestId("undelivered-redirect")).toBeNull();
    unmount();
    route.redirected = true;
    show();
    expect(screen.getByTestId("undelivered-redirect")).toHaveTextContent("goes to the main conversation");
  });
});
