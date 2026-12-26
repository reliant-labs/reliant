// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Automations: "Skip all approvals" is offered, saved as skip_all,
 * and says what it skips, which cards stay and why, and whose turn it needs.
 */

import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const state = vi.hoisted(() => ({
  account: [] as Array<{ key: string; value: string }>,
  project: [] as Array<{ key: string; value: string }>,
  currentProject: null as { id: string; name: string } | null,
  save: vi.fn(),
  remove: vi.fn(),
}));

vi.mock("@/hooks/settings-service-hooks_gen", () => ({
  useListSettings: ({ projectId }: { projectId?: string }) => ({
    data: { settings: projectId ? state.project : state.account },
    isLoading: false,
  }),
  useBatchUpsertSettings: () => ({ isPending: false, error: null, mutate: state.save }),
  useDeleteSetting: () => ({ isPending: false, error: null, mutate: state.remove }),
}));
// Has its own test (TimeZoneSetting.test.tsx).
vi.mock("../TimeZoneSetting", () => ({ TimeZoneSetting: () => null }));
vi.mock("@/store/projectStore", () => ({
  useProjectStore: (select: (s: { currentProject: typeof state.currentProject }) => unknown) =>
    select({ currentProject: state.currentProject }),
}));

import { AutomationSettings, parseAutomationApprovalMode } from "../AutomationSettings";

const KEY = "automation.approvals";

beforeEach(() => {
  state.account = [];
  state.project = [];
  state.currentProject = null;
  state.save.mockReset();
  state.remove.mockReset();
});

describe("AutomationSettings", () => {
  it("saves Skip all approvals for the account", () => {
    render(<AutomationSettings />);
    expect(screen.getByRole("radio", { name: "When a change widens its power (default)" })).toBeChecked();
    fireEvent.click(screen.getByRole("radio", { name: "Skip all approvals" }));
    expect(state.save).toHaveBeenCalledWith({ settings: [{ key: KEY, value: "skip_all" }], projectId: undefined });
  });

  it("saves it for one project, and shows the account's choice as inherited", () => {
    state.account = [{ key: KEY, value: "skip_all" }];
    state.currentProject = { id: "p1", name: "shop" };
    render(<AutomationSettings />);
    const project = within(screen.getByRole("radiogroup", { name: "Automation approvals for this project" }));
    expect(project.getByRole("radio", { name: "Use the account setting" })).toHaveAccessibleDescription(
      "Currently: Skip all approvals",
    );
    fireEvent.click(project.getByRole("radio", { name: "Skip all approvals" }));
    expect(state.save).toHaveBeenCalledWith({ settings: [{ key: KEY, value: "skip_all" }], projectId: "p1" });
  });

  it.each([
    /when you wrote the latest message/,
    /stored secrets/,
    /workflows that use secrets/,
    /prospect emails/,
    /Forge Changes/,
    /Delete automations, which cannot be undone/,
    /connect a new account or credential, because/,
    /approve or deny requests itself, because/,
    /protected environment, such as production, because/,
    /reliant secret exec in a shell, because/,
    /If someone you share a chat with wrote the latest message, you still get the card/,
    /Runs with nobody in the chat skip nothing extra/,
    /Your organization can require cards/,
  ])("says %s", (text) => {
    render(<AutomationSettings />);
    expect(screen.getByRole("radio", { name: "Skip all approvals" })).toHaveAccessibleDescription(text);
  });

  it("reads an unknown stored value as no choice", () => {
    expect(parseAutomationApprovalMode("skip_all")).toBe("skip_all");
    expect(parseAutomationApprovalMode("skip-all")).toBeUndefined();
  });
});
