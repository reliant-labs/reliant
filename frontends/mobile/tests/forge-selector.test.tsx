import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { ForgeSelector } from "../src/components/forge-selector";
import { setSessionToken } from "../src/lib/auth/session-token";
import { ControlPlaneReadError } from "../src/lib/control-plane-read";
import { listForgeApps, listForgeEnvironments } from "../src/lib/forge-roster";
import { listMyOrganizations } from "../src/lib/organizations";

jest.mock("../src/lib/forge-roster", () => ({
  listForgeApps: jest.fn(),
  listForgeEnvironments: jest.fn(),
}));
jest.mock("../src/lib/organizations", () => ({ listMyOrganizations: jest.fn() }));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({
    ink: "black",
    quiet: "gray",
    border: "gray",
    action: "blue",
    surface: "white",
  }),
}));
const apps = jest.mocked(listForgeApps);
const envs = jest.mocked(listForgeEnvironments);
const memberships = jest.mocked(listMyOrganizations);
const org = { id: "a", name: "Acme", isDefault: false };
function button(tree: ReturnType<typeof create>, label: string) {
  return tree.root.findAll(
    (node) =>
      node.props.accessibilityRole === "button" &&
      (node.props.accessibilityLabel === label ||
        node.findAll(
          (child) =>
            typeof child.props.children === "string" && child.props.children.includes(label),
        ).length > 0),
  )[0];
}
const content = (tree: ReturnType<typeof create>) => JSON.stringify(tree.toJSON());

it("loads only on expansion, requires explicit choices, and clears them on refresh denial", async () => {
  memberships.mockReset();
  apps.mockReset();
  envs.mockReset();
  memberships.mockResolvedValue({ organizations: [org], defaultOrgId: "a" });
  apps.mockResolvedValueOnce({ orgId: "a", apps: ["service"] });
  envs.mockResolvedValueOnce([{ id: "e", name: "production" }]);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ForgeSelector org={org} />);
  });
  expect(memberships).not.toHaveBeenCalled();
  await act(async () => {
    button(tree, "Vulnerabilities and test runs").props.onPress();
  });
  expect(envs).not.toHaveBeenCalled();
  expect(button(tree, "App service").props.accessibilityState.selected).toBe(false);
  await act(async () => {
    button(tree, "App service").props.onPress();
  });
  expect(button(tree, "Environment production").props.accessibilityState.selected).toBe(false);
  await act(async () => {
    button(tree, "Environment production").props.onPress();
  });
  expect(button(tree, "Environment production").props.accessibilityState.selected).toBe(true);
  apps.mockRejectedValueOnce(new ControlPlaneReadError("denied"));
  await act(async () => {
    button(tree, "Refresh Forge apps").props.onPress();
  });
  expect(content(tree)).toContain("don't have access");
  expect(content(tree)).not.toContain("production");
  await act(async () => {
    tree.unmount();
  });
});

it("never offers app A environments after choosing app B, even before cleanup", async () => {
  memberships.mockReset();
  apps.mockReset();
  envs.mockReset();
  memberships.mockResolvedValue({ organizations: [org], defaultOrgId: "a" });
  apps.mockResolvedValue({ orgId: "a", apps: ["A", "B"] });
  let resolveA!: (value: { id: string; name: string }[]) => void;
  let resolveB!: (value: { id: string; name: string }[]) => void;
  envs.mockImplementation(
    (_roster, app) =>
      new Promise((resolve) => {
        if (app === "A") resolveA = resolve;
        else resolveB = resolve;
      }),
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ForgeSelector org={org} />);
  });
  await act(async () => {
    button(tree, "Vulnerabilities and test runs").props.onPress();
  });
  await act(async () => {
    button(tree, "App A").props.onPress();
  });
  const signalA = envs.mock.calls[0][2];
  await act(async () => {
    button(tree, "App B").props.onPress();
    expect(signalA.aborted).toBe(false);
    resolveA([{ id: "old", name: "A only" }]);
    await Promise.resolve();
  });
  expect(button(tree, "App B").props.accessibilityState.selected).toBe(true);
  expect(
    tree.root.findAll((node) => node.props.accessibilityLabel === "Environment A only"),
  ).toHaveLength(0);
  await act(async () => {
    resolveB([{ id: "new", name: "B only" }]);
  });
  expect(button(tree, "Environment B only").props.accessibilityState.selected).toBe(false);
  expect(content(tree)).not.toContain("A only");
  await act(async () => {
    tree.unmount();
  });
});

it("aborts reads and ignores late results when identity changes", async () => {
  memberships.mockReset();
  apps.mockReset();
  envs.mockReset();
  memberships.mockResolvedValue({ organizations: [org], defaultOrgId: "a" });
  let resolve!: (value: { orgId: string; apps: string[] }) => void;
  apps.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ForgeSelector org={org} />);
  });
  await act(async () => {
    button(tree, "Vulnerabilities and test runs").props.onPress();
  });
  const signal = apps.mock.calls[0][2];
  await act(async () => {
    setSessionToken("another-identity");
    resolve({ orgId: "a", apps: ["old"] });
  });
  expect(signal.aborted).toBe(true);
  expect(content(tree)).not.toContain("old");
  await act(async () => {
    tree.unmount();
  });
});
