// Copyright (c) 2026 Reliant Labs

/**
 * The room every header leaves for the macOS window buttons. They are drawn in
 * screen points and do not zoom with the page, so the room is divided by the
 * page's zoom, as the desktop app says it (REL-50).
 */

import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { useTitleBarChrome } from "../useTitleBarChrome";

function desktopApp(over: { platform?: string; zoom?: () => number; fullscreen?: boolean } = {}) {
  (window as { electronAPI?: unknown }).electronAPI = {
    platform: over.platform ?? "darwin",
    getFullscreenStatus: async () => over.fullscreen ?? false,
    getZoomFactor: over.zoom,
  };
}

afterEach(() => {
  delete (window as { electronAPI?: unknown }).electronAPI;
});

describe("useTitleBarChrome's room for the macOS window buttons", () => {
  it("follows the page's zoom", () => {
    let zoom = 0.8;
    desktopApp({ zoom: () => zoom });
    const { result } = renderHook(() => useTitleBarChrome());
    expect(result.current.trafficLightPadding).toBe("100px");
    act(() => {
      zoom = 2;
      window.dispatchEvent(new Event("resize"));
    });
    expect(result.current.trafficLightPadding).toBe("40px");
  });

  it("is 80px in a desktop app that does not say its zoom", () => {
    desktopApp();
    expect(renderHook(() => useTitleBarChrome()).result.current.trafficLightPadding).toBe("80px");
  });

  it("is the caller's own padding where no window buttons are over it", async () => {
    const padding = (options = {}) => renderHook(() => useTitleBarChrome({ collapsedPadding: "8px", ...options })).result;
    expect(padding().current.trafficLightPadding).toBe("8px");
    desktopApp({ platform: "win32", zoom: () => 0.5 });
    expect(padding().current.trafficLightPadding).toBe("8px");
    desktopApp({ zoom: () => 0.5 });
    expect(padding({ alignedToWindowEdge: false }).current.trafficLightPadding).toBe("8px");
    desktopApp({ zoom: () => 0.5, fullscreen: true });
    const full = padding();
    await waitFor(() => expect(full.current.trafficLightPadding).toBe("8px"));
  });
});
