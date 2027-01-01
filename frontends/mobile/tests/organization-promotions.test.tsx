import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Linking } from "react-native";
import { OrganizationPromotions } from "../src/components/organization-promotions";
import { ControlPlaneReadError } from "../src/lib/control-plane-read";
import { listOrganizationPromotions, type PromotionPage } from "../src/lib/promotions";

jest.mock("../src/lib/promotions", () => ({ listOrganizationPromotions: jest.fn() }));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({
    ink: "black",
    quiet: "gray",
    border: "gray",
    action: "blue",
    surface: "white",
  }),
}));
const read = jest.mocked(listOrganizationPromotions);
const org = { id: "a", name: "Acme", isDefault: false };
const page: PromotionPage = {
  promotions: [
    {
      id: "p",
      version: "nightly",
      environment: "prod",
      environmentId: "env-prod",
      promotedAt: "2026-01-01T00:00:00Z",
      kind: "rollback",
      targets: ["api"],
    },
  ],
  truncated: true,
};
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

it("loads lazily, displays ledger details and clears on denial", async () => {
  read.mockReset().mockResolvedValueOnce(page);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationPromotions org={org} />);
  });
  expect(read).not.toHaveBeenCalled();
  await act(async () => {
    button(tree, "Recent promotions").props.onPress();
  });
  expect(read.mock.calls[0][0]).toEqual(org);
  expect(content(tree)).toContain("nightly");
  expect(content(tree)).toContain("Rollback");
  expect(content(tree)).toContain("Targets: api");
  expect(content(tree)).toContain("older results are omitted");
  const open = jest.spyOn(Linking, "openURL").mockResolvedValueOnce(undefined);
  await act(async () => {
    button(tree, "Browse apps on web").props.onPress();
  });
  expect(open).toHaveBeenCalledWith("https://app.reliantlabs.io/o/a/projects?show=apps");
  read.mockRejectedValueOnce(new ControlPlaneReadError("denied"));
  await act(async () => {
    button(tree, "Refresh promotions").props.onPress();
  });
  expect(content(tree)).not.toContain("nightly");
  expect(content(tree)).toContain("don't have access");
  await act(async () => {
    tree.unmount();
  });
  open.mockRestore();
});

it("aborts old organization requests and suppresses unsafe browser links", async () => {
  read.mockReset();
  let resolve!: (page: PromotionPage) => void;
  read.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationPromotions org={org} />);
  });
  await act(async () => {
    button(tree, "Recent promotions").props.onPress();
  });
  const signal = read.mock.calls[0][1];
  read.mockResolvedValueOnce({ promotions: [], truncated: false });
  await act(async () => {
    tree.update(<OrganizationPromotions org={{ ...org, id: "../evil" }} />);
    resolve(page);
  });
  expect(signal.aborted).toBe(true);
  expect(content(tree)).not.toContain("nightly");
  expect(content(tree)).toContain("No promotions returned");
  expect(content(tree)).not.toContain("Browse apps on web");
  await act(async () => {
    tree.unmount();
  });
});
