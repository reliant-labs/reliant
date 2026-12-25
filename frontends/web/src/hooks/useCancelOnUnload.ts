import { useEffect } from "react";
import { useChatStore } from "../store/chatStore";
import { useIsChatRunning } from "../store/activityStore";
import { getChatFromCache } from "./chat-queries";

// Best-effort cancel when the browser tab/window is closed or navigated away.
// Not on beforeunload: the person may still be asked, and stay.
export function useCancelOnUnload() {
  const activeChatId = useChatStore((state) => state.activeChatId);
  const chatId = activeChatId;
  const isChatBusy = useIsChatRunning(chatId || "");

  useEffect(() => {
    const handler = () => {
      // Only act if there's active work, on a run of the person's own: a
      // member follows someone else's chat's activity, never cancels it.
      if (!isChatBusy || !chatId || getChatFromCache(chatId)?.viewerAccess) return;

      try {
        // Determine base URL - use grpcUrl
        let base = "";
        if (window.RELIANT_CONFIG?.grpcUrl) {
          base = window.RELIANT_CONFIG.grpcUrl;
        } else {
          base = `${window.location.protocol}//${window.location.host}`;
        }

        const url = `${base}/reliant.v1.ChatService/CancelChat`;

        const body = JSON.stringify({ chatId: chatId });
        const payload = new Blob([body], { type: "application/json" });

        if (navigator.sendBeacon) {
          navigator.sendBeacon(url, payload);
        } else {
          fetch(url, {
            method: "POST",
            body,
            headers: {
              "Content-Type": "application/json",
              "Connect-Protocol-Version": "1",
            },
            keepalive: true,
          }).catch(() => {});
        }
      } catch {
        // Ignore errors - unload context is fragile
      }
    };

    window.addEventListener("pagehide", handler);
    return () => window.removeEventListener("pagehide", handler);
  }, [chatId, isChatBusy]);
}
