// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Integrations' count (navConfig/settings.tsx): the access requests
 * waiting on the viewer (NavCtx `connectionRequests`, filled by
 * useConnectionRequestsBadge on a Settings page for the connections the
 * viewer administers), and nothing at zero or before it is known.
 */

import { render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { settingsPath } from "@/lib/paths";

import { hybridNav, type NavCtx } from "../navConfig";
import { connectionRequestsBadge } from "../navConfig/settings";
import { NavRenderer } from "../NavRenderer";

function ctxAt(pathname: string, connectionRequests?: number): NavCtx {
  return {
    pathname,
    search: {},
    mode: "one",
    projectId: "p1",
    projectName: "shop",
    app: null,
    console: null,
    page: null,
    orgPage: null,
    ...(connectionRequests === undefined ? {} : { connectionRequests }),
  };
}

describe("Settings › Integrations' access-request count", () => {
  it("counts the requests waiting on the viewer", () => {
    expect(connectionRequestsBadge(ctxAt(settingsPath("integrations"), 2))).toEqual({ type: "count", value: 2, label: "access requests waiting" });
    expect(connectionRequestsBadge(ctxAt(settingsPath("integrations"), 1))).toMatchObject({ value: 1, label: "access request waiting" });
  });

  it("draws nothing at zero, or before the count is known", () => {
    expect(connectionRequestsBadge(ctxAt(settingsPath("integrations"), 0))).toBeUndefined();
    expect(connectionRequestsBadge(ctxAt(settingsPath("integrations")))).toBeUndefined();
  });

  it("sits after the Integrations row on a Settings page", () => {
    render(<NavRenderer config={hybridNav} ctx={ctxAt(settingsPath("account"), 3)} slots={{}} onNavigate={vi.fn()} />);
    const row = screen.getByTestId("nav-settings-integrations");
    expect(row).toHaveTextContent("Integrations");
    expect(within(row).getByText("3")).toBeInTheDocument();
    expect(within(row).getByText("access requests waiting")).toHaveClass("sr-only");
  });
});
