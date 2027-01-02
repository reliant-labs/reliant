import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { ForgeSelector } from "../src/components/forge-selector";
import { ControlPlaneReadError, controlPlaneRead } from "../src/lib/control-plane-read";
import { listForgeApps, listForgeEnvironments } from "../src/lib/forge-roster";
import { listMyOrganizations } from "../src/lib/organizations";

jest.mock("../src/lib/control-plane-read", () => ({
  controlPlaneRead: jest.fn(),
  ControlPlaneReadError: class extends Error {
    kind = "denied";
  },
}));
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
const org = { id: "o", name: "Org", isDefault: false };
const find = (tree: ReturnType<typeof create>, label: string) =>
  tree.root.findByProps({ accessibilityLabel: label });

it("opens lazily, shares revalidation, and synchronously aborts old scope on environment switch", async () => {
  jest.mocked(listMyOrganizations).mockResolvedValue({ organizations: [org], defaultOrgId: "o" });
  jest.mocked(listForgeApps).mockResolvedValue({ orgId: "o", apps: ["app"] });
  jest.mocked(listForgeEnvironments).mockResolvedValue([
    { id: "one", name: "One" },
    { id: "two", name: "Two" },
  ]);
  const read = jest.mocked(controlPlaneRead);
  read.mockReset();
  let resolve!: (body: unknown) => void;
  read.mockImplementation(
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
    find(tree, "Vulnerabilities and test runs").props.onPress();
  });
  await act(async () => {
    find(tree, "App app").props.onPress();
  });
  await act(async () => {
    find(tree, "Environment One").props.onPress();
  });
  expect(read).not.toHaveBeenCalled();
  await act(async () => {
    find(tree, "Vulnerabilities").props.onPress();
    find(tree, "Recent Test Runs").props.onPress();
  });
  expect(read).toHaveBeenCalledTimes(2);
  expect(listForgeEnvironments).toHaveBeenCalledTimes(2);
  const oldSignals = read.mock.calls.map((call) => call[1]);
  await act(async () => {
    find(tree, "Environment Two").props.onPress();
    expect(oldSignals.every((signal) => signal.aborted)).toBe(true);
    resolve({});
  });
  expect(find(tree, "Vulnerabilities").props.accessibilityState.expanded).toBe(false);
  expect(read).toHaveBeenCalledTimes(2);
  await act(async () => {
    tree.unmount();
  });
});

it("preserves both current environment results when prior reads finish late", async () => {
  jest.mocked(listMyOrganizations).mockResolvedValue({ organizations: [org], defaultOrgId: "o" });
  jest.mocked(listForgeApps).mockResolvedValue({ orgId: "o", apps: ["app"] });
  jest
    .mocked(listForgeEnvironments)
    .mockReset()
    .mockResolvedValue([
      { id: "one", name: "One" },
      { id: "two", name: "Two" },
    ]);
  const pending: { resolve: (body: unknown) => void; reject: (error: Error) => void }[] = [];
  const read = jest.mocked(controlPlaneRead).mockReset();
  read.mockImplementation(
    () => new Promise((resolve, reject) => pending.push({ resolve, reject })),
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ForgeSelector org={org} />);
  });
  await act(async () => {
    find(tree, "Vulnerabilities and test runs").props.onPress();
  });
  await act(async () => {
    find(tree, "App app").props.onPress();
  });
  await act(async () => {
    find(tree, "Environment One").props.onPress();
  });
  await act(async () => {
    find(tree, "Vulnerabilities").props.onPress();
    find(tree, "Recent Test Runs").props.onPress();
  });
  expect(pending).toHaveLength(2);
  await act(async () => {
    find(tree, "Environment Two").props.onPress();
  });
  await act(async () => {
    find(tree, "Vulnerabilities").props.onPress();
    find(tree, "Recent Test Runs").props.onPress();
  });
  expect(pending).toHaveLength(4);
  expect(read.mock.calls.map(([scope]) => scope)).toEqual([
    { vulnerabilitySummary: { orgId: "o", project: "app", environmentId: "one" } },
    { recentTestRuns: { orgId: "o", project: "app", environmentId: "one" } },
    { vulnerabilitySummary: { orgId: "o", project: "app", environmentId: "two" } },
    { recentTestRuns: { orgId: "o", project: "app", environmentId: "two" } },
  ]);
  await act(async () => {
    pending[2].resolve({
      environments: [
        {
          environmentId: "two",
          environmentName: "NewEnv",
          releaseId: "r",
          releaseVersion: "new-release",
          counts: {},
          coverage: {},
        },
      ],
    });
    pending[3].resolve({
      runs: [{ runId: "2", project: "app", environmentId: "two", lane: "new-run" }],
    });
  });
  const before = JSON.stringify(tree.toJSON());
  expect(before).toContain("new-release");
  expect(before).toContain("new-run");
  await act(async () => {
    pending[0].resolve({
      environments: [
        {
          environmentId: "one",
          environmentName: "OldEnv",
          releaseId: "r",
          releaseVersion: "old-release",
          counts: {},
          coverage: {},
        },
      ],
    });
    pending[1].reject(new ControlPlaneReadError("denied"));
  });
  const after = JSON.stringify(tree.toJSON());
  expect(after).toContain("new-release");
  expect(after).toContain("new-run");
  expect(after).not.toContain("old-release");
  expect(after).not.toContain("Access denied");
  expect(after).not.toContain("Recent Test Runs unavailable");
  await act(async () => {
    tree.unmount();
  });
});

it("retirement of an environment ID clears both sections without a feature read", async () => {
  jest.mocked(listMyOrganizations).mockResolvedValue({ organizations: [org], defaultOrgId: "o" });
  jest.mocked(listForgeApps).mockResolvedValue({ orgId: "o", apps: ["app"] });
  jest
    .mocked(listForgeEnvironments)
    .mockReset()
    .mockResolvedValueOnce([{ id: "old", name: "Prod" }])
    .mockResolvedValueOnce([{ id: "new", name: "Prod" }]);
  jest.mocked(controlPlaneRead).mockReset();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ForgeSelector org={org} />);
  });
  await act(async () => {
    find(tree, "Vulnerabilities and test runs").props.onPress();
  });
  await act(async () => {
    find(tree, "App app").props.onPress();
  });
  await act(async () => {
    find(tree, "Environment Prod").props.onPress();
  });
  await act(async () => {
    find(tree, "Vulnerabilities").props.onPress();
  });
  expect(controlPlaneRead).not.toHaveBeenCalled();
  expect(tree.root.findAllByProps({ accessibilityLabel: "Vulnerabilities" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Environment Prod" })).toHaveLength(0);
  expect(JSON.stringify(tree.toJSON())).toContain("This selection is no longer available");
  await act(async () => {
    tree.unmount();
  });
});
