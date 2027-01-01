import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { WorkspaceSettings } from "../src/components/workspace-panels";
import type { Organization } from "../src/lib/organizations";

const never = () => new Promise<never>(() => {});
jest.mock("../src/lib/alerts", () => ({
  listAlerts: jest.fn(never),
  alertsBrowserUrl: () => undefined,
}));
jest.mock("../src/lib/issues", () => ({ listOrganizationIssues: jest.fn(never) }));
jest.mock("../src/lib/promotions", () => ({ listOrganizationPromotions: jest.fn(never) }));
jest.mock("../src/lib/organizations", () => ({ listMyOrganizations: jest.fn(never) }));
jest.mock("../src/lib/forge-roster", () => ({
  listForgeApps: jest.fn(never),
  listForgeEnvironments: jest.fn(never),
}));

const panels = [
  "Forge app and environment",
  "Organization alerts",
  "Organization issues",
  "Recent promotions",
];
const acme: Organization = { id: "a", name: "Acme", isDefault: true };
const beta: Organization = { id: "b", name: "Beta", isDefault: false };

let consoleError: jest.SpiedFunction<typeof console.error>;
beforeEach(() => {
  consoleError = jest.spyOn(console, "error").mockImplementation(() => {});
});
afterEach(() => consoleError.mockRestore());

const duplicateKeyErrors = () =>
  consoleError.mock.calls.filter((call) => String(call[0]).includes("same key"));

it("keys each panel separately and resets every one when the organization changes", async () => {
  const logout = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkspaceSettings organization={acme} logout={logout} />);
  });
  const trigger = (label: string) =>
    tree.root.findAll((node) => node.props.accessibilityLabel === label && !!node.props.onPress)[0];
  for (const label of panels) {
    await act(async () => trigger(label).props.onPress());
    expect(trigger(label).props.accessibilityState).toEqual({ expanded: true });
  }

  await act(async () => {
    tree.update(<WorkspaceSettings organization={beta} logout={logout} />);
  });
  for (const label of panels) {
    expect([label, trigger(label).props.accessibilityState]).toEqual([label, { expanded: false }]);
  }
  expect(JSON.stringify(tree.toJSON())).not.toContain("Acme");
  expect(duplicateKeyErrors()).toEqual([]);
  await act(async () => tree.unmount());
});
