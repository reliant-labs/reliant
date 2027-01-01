import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Linking } from "react-native";
import { OrganizationIssues } from "../src/components/organization-issues";
import { setSessionToken } from "../src/lib/auth/session-token";
import { ControlPlaneReadError } from "../src/lib/control-plane-read";
import { listOrganizationIssues, type IssuePage } from "../src/lib/issues";

jest.mock("../src/lib/issues", () => ({ listOrganizationIssues: jest.fn() }));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({
    ink: "black",
    quiet: "gray",
    border: "gray",
    action: "blue",
    surface: "white",
  }),
}));
const read = jest.mocked(listOrganizationIssues);
const org = { id: "a", name: "Acme", isDefault: false };
const page: IssuePage = {
  issues: [
    {
      id: "i",
      title: "Issue A",
      status: "new",
      platform: "server",
      service: "api",
      environment: "prod",
      lastSeenAt: "2026-01-01T00:00:00Z",
    },
  ],
  hasMore: true,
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

it("loads lazily, labels a partial page, and clears rows on denial and session errors", async () => {
  read.mockReset();
  read.mockResolvedValueOnce(page);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationIssues org={org} />);
  });
  expect(read).not.toHaveBeenCalled();
  await act(async () => {
    button(tree, "Organization issues").props.onPress();
  });
  expect(read.mock.calls[0][0]).toEqual(org);
  expect(content(tree)).toContain("Issue A");
  expect(content(tree)).toContain("Showing first page · More in Forge");
  read.mockRejectedValueOnce(new ControlPlaneReadError("denied"));
  await act(async () => {
    button(tree, "Refresh issues").props.onPress();
  });
  expect(content(tree)).not.toContain("Issue A");
  expect(content(tree)).toContain("don't have access");
  read.mockRejectedValueOnce(new ControlPlaneReadError("unauthenticated"));
  await act(async () => {
    button(tree, "Refresh issues").props.onPress();
  });
  expect(content(tree)).toContain("Your session is unavailable");
  read.mockResolvedValueOnce({ issues: [], hasMore: false });
  await act(async () => {
    button(tree, "Refresh issues").props.onPress();
  });
  expect(content(tree)).toContain("No open issues seen in the last 24 hours.");
  await act(async () => {
    tree.unmount();
  });
});

it("aborts on close and organization retirement and ignores late results", async () => {
  read.mockReset();
  let resolve!: (page: IssuePage) => void;
  read.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationIssues org={org} />);
  });
  await act(async () => {
    button(tree, "Organization issues").props.onPress();
  });
  const signal = read.mock.calls[0][1];
  await act(async () => {
    button(tree, "Organization issues").props.onPress();
    resolve(page);
  });
  expect(signal.aborted).toBe(true);
  expect(content(tree)).not.toContain("Issue A");
  read.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  await act(async () => {
    button(tree, "Organization issues").props.onPress();
  });
  const previous = read.mock.calls[1][1];
  read.mockResolvedValueOnce({ issues: [], hasMore: false });
  await act(async () => {
    tree.update(<OrganizationIssues org={{ id: "b", name: "Beta", isDefault: false }} />);
    resolve(page);
  });
  expect(previous.aborted).toBe(true);
  expect(content(tree)).not.toContain("Issue A");
  expect(read.mock.calls[2][0]?.id).toBe("b");
  await act(async () => {
    tree.unmount();
  });
});

it("retires the panel on identity change and opens only the fixed Errors URL", async () => {
  read.mockReset();
  read.mockResolvedValueOnce(page);
  const open = jest.spyOn(Linking, "openURL").mockResolvedValueOnce(undefined);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationIssues org={org} />);
  });
  await act(async () => {
    button(tree, "Organization issues").props.onPress();
  });
  await act(async () => {
    button(tree, "Open Errors in browser").props.onPress();
  });
  expect(open).toHaveBeenCalledWith("https://app.reliantlabs.io/o/a/observability/errors");
  await act(async () => {
    setSessionToken("another-person");
  });
  expect(content(tree)).not.toContain("Issue A");
  await act(async () => {
    tree.unmount();
    setSessionToken(null);
  });
  open.mockRestore();
});

it("says which window it covers, so older open issues are not reported as absent", async () => {
  read.mockReset();
  read.mockResolvedValueOnce({ issues: [], hasMore: false });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<OrganizationIssues org={{ id: "a", name: "Acme", isDefault: false }} />);
  });
  expect(button(tree, "Organization issues").props.accessibilityValue).toEqual({
    text: "All environments · Last 24 hours · Acme",
  });
  await act(async () => {
    button(tree, "Organization issues").props.onPress();
  });
  expect(content(tree)).toContain("No open issues seen in the last 24 hours.");
  expect(content(tree)).not.toContain("returned for this organization");
  await act(async () => {
    tree.unmount();
  });
});
