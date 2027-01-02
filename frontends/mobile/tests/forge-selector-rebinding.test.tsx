import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { ForgeSelector } from "../src/components/forge-selector";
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

it("aborts a pending environment read and clears selection when the organization changes", async () => {
  const a = { id: "a", name: "Acme", isDefault: false };
  const b = { id: "b", name: "Beta", isDefault: false };
  jest.mocked(listMyOrganizations).mockResolvedValue({ organizations: [a, b], defaultOrgId: "a" });
  jest
    .mocked(listForgeApps)
    .mockImplementation(async (_memberships, orgId) => ({
      orgId,
      apps: [orgId === "a" ? "old app" : "new app"],
    }));
  let resolve!: (value: { id: string; name: string }[]) => void;
  jest.mocked(listForgeEnvironments).mockImplementation(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  let tree!: ReturnType<typeof create>;
  const press = (label: string) =>
    tree.root.findAll((node) => node.props.accessibilityLabel === label)[0].props.onPress();
  await act(async () => {
    tree = create(<ForgeSelector key={a.id} org={a} />);
  });
  await act(async () => {
    press("Vulnerabilities and test runs");
  });
  await act(async () => {
    press("App old app");
  });
  const signal = jest.mocked(listForgeEnvironments).mock.calls[0][2];
  await act(async () => {
    tree.update(<ForgeSelector key={b.id} org={b} />);
    resolve([{ id: "old", name: "old environment" }]);
  });
  expect(signal.aborted).toBe(true);
  expect(JSON.stringify(tree.toJSON())).not.toContain("old environment");
  await act(async () => {
    press("Vulnerabilities and test runs");
  });
  expect(JSON.stringify(tree.toJSON())).toContain("new app");
  expect(JSON.stringify(tree.toJSON())).not.toContain("old app");
  await act(async () => {
    tree.unmount();
  });
});
