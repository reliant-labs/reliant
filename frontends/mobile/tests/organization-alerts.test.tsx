import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { OrganizationAlerts } from "../src/components/organization-alerts";
import { listAlerts, type Alert } from "../src/lib/alerts";
import { ControlPlaneReadError } from "../src/lib/control-plane-read";

jest.mock("../src/lib/alerts", () => ({
  listAlerts: jest.fn(),
  alertsBrowserUrl: () => "https://app.reliantlabs.io/o/acme/observability/alerts",
}));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({
    ink: "black",
    quiet: "gray",
    border: "gray",
    action: "blue",
    surface: "white",
  }),
}));
const read = jest.mocked(listAlerts);
const org = { id: "a", name: "Acme", isDefault: false };
const row: Alert = { rule: "CPU high", fingerprint: "f", state: "firing", envId: "" };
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
function content(tree: ReturnType<typeof create>) {
  return JSON.stringify(tree.toJSON());
}

it("requests only while open, clears denial permanently, and ignores retired responses", async () => {
  read.mockReset();
  read.mockResolvedValueOnce([row]);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationAlerts org={org} />);
  });
  expect(read).not.toHaveBeenCalled();
  await act(async () => {
    button(tree, "Organization alerts").props.onPress();
  });
  expect(content(tree)).toContain("CPU high");
  expect(read.mock.calls[0][0]).toBe("a");
  read.mockRejectedValueOnce(new ControlPlaneReadError("denied"));
  await act(async () => {
    button(tree, "Refresh alerts").props.onPress();
  });
  expect(content(tree)).not.toContain("CPU high");
  expect(content(tree)).toContain("don't have access");
  let resolve!: (rows: Alert[]) => void;
  read.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  await act(async () => {
    button(tree, "Refresh alerts").props.onPress();
  });
  expect(content(tree)).not.toContain("CPU high");
  await act(async () => {
    button(tree, "Organization alerts").props.onPress();
    resolve([row]);
  });
  expect(content(tree)).not.toContain("CPU high");
  read.mockResolvedValueOnce([]);
  await act(async () => {
    button(tree, "Organization alerts").props.onPress();
  });
  expect(content(tree)).toContain("No active alerts");
  expect(content(tree)).not.toContain("CPU high");
  await act(async () => {
    tree.unmount();
  });
});

it("labels transient stale data and retires it immediately on an organization switch", async () => {
  read.mockReset();
  read.mockResolvedValueOnce([row]);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationAlerts org={org} />);
  });
  await act(async () => {
    button(tree, "Organization alerts").props.onPress();
  });
  read.mockRejectedValueOnce(new Error("offline"));
  await act(async () => {
    button(tree, "Refresh alerts").props.onPress();
  });
  expect(content(tree)).toContain("Last known results");
  expect(content(tree)).toContain("CPU high");
  let resolve!: (rows: Alert[]) => void;
  read.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  await act(async () => {
    button(tree, "Refresh alerts").props.onPress();
  });
  read.mockResolvedValueOnce([]);
  await act(async () => {
    tree.update(<OrganizationAlerts org={{ id: "b", name: "Beta", isDefault: false }} />);
    resolve([row]);
  });
  expect(content(tree)).not.toContain("CPU high");
  expect(content(tree)).toContain("No active alerts");
  expect(read.mock.calls.at(-1)?.[0]).toBe("b");
  await act(async () => {
    tree.unmount();
  });
});

it("tells a screen reader which organization the alerts belong to", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationAlerts org={org} />);
  });
  expect(button(tree, "Organization alerts").props.accessibilityValue).toEqual({
    text: "All environments · Acme",
  });
  await act(async () => {
    tree.unmount();
  });
});
