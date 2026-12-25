import { renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";

vi.mock("../../store/activityStore", () => ({ useIsChatRunning: () => true }));
vi.mock("../../store/chatStore", () => ({ useChatStore: (select: (s: { activeChatId: string }) => unknown) => select({ activeChatId: "c1" }) }));

import { useCancelOnUnload } from "../useCancelOnUnload";

afterEach(() => vi.unstubAllGlobals());

it("stops the chat when the page goes, not while the person is asked whether to leave", () => {
  const sendBeacon = vi.fn((_url: string, _body: Blob) => true);
  vi.stubGlobal("navigator", { sendBeacon });
  renderHook(() => useCancelOnUnload());
  window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
  expect(sendBeacon).not.toHaveBeenCalled();
  window.dispatchEvent(new Event("pagehide"));
  expect(sendBeacon).toHaveBeenCalledOnce();
  expect(sendBeacon.mock.calls[0]![0]).toContain("/CancelChat");
});
