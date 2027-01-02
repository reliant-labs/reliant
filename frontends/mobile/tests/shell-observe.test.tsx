import { beforeEach, expect, it, jest } from "@jest/globals";
import { Text } from "react-native";
import { act, create } from "react-test-renderer";
import { listAlerts, type Alert } from "../src/lib/alerts";
import { getIdentityEpoch, setSessionToken } from "../src/lib/auth/session-token";
import { ControlPlaneReadError } from "../src/lib/control-plane-read";
import { listOrganizationIssues, type IssuePage } from "../src/lib/issues";
import { listOrganizationPromotions, type PromotionPage } from "../src/lib/promotions";
import { ShellContext, type Shell } from "../src/shell/context";
import { ObserveScreen } from "../src/shell/screens/observe";

jest.mock("../src/lib/alerts", () => ({
  listAlerts: jest.fn(),
  alertsBrowserUrl: () => undefined,
}));
jest.mock("../src/lib/issues", () => ({ listOrganizationIssues: jest.fn() }));
jest.mock("../src/lib/promotions", () => ({ listOrganizationPromotions: jest.fn() }));
jest.mock("../src/components/forge-selector", () => ({ ForgeSelector: () => null }));
jest.mock("react-native-safe-area-context", () => ({
  useSafeAreaInsets: () => ({ left: 0, right: 0, top: 0, bottom: 0 }),
}));

let mockFontScale = 1;
jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  __esModule: true,
  default: () => ({ width: 951, height: 669, scale: 3, fontScale: mockFontScale }),
}));

const alerts = jest.mocked(listAlerts);
const issues = jest.mocked(listOrganizationIssues);
const promotions = jest.mocked(listOrganizationPromotions);
const acme = { id: "a", name: "Acme", isDefault: true };
const beta = { id: "b", name: "Beta", isDefault: false };

const firing: Alert = {
  rule: "Acme checkout errors",
  fingerprint: "1",
  state: "firing",
  envId: "e1",
};
const seenAt = new Date(Date.now() - 5 * 60_000).toISOString();
const issue: IssuePage = {
  issues: [
    {
      id: "i",
      title: "Acme TypeError",
      status: "new",
      platform: "server",
      service: "api",
      environment: "prod",
      lastSeenAt: seenAt,
    },
  ],
  hasMore: false,
};
const none: IssuePage = { issues: [], hasMore: false };
const ledger: PromotionPage = {
  promotions: [
    {
      id: "p",
      version: "v1",
      environment: "Production",
      environmentId: "e1",
      promotedAt: seenAt,
      kind: "promote",
      targets: ["api"],
    },
  ],
  truncated: false,
};

function shell(organization: typeof acme, selected: Shell["selected"] = "observe"): Shell {
  return {
    selected,
    agentsVisible: selected === "agents",
    trailingInset: 0,
    leadingInset: 0,
    session: {
      status: "ready",
      readOnly: false,
      orgId: organization.id,
      organizations: [acme, beta],
      organization,
      selectOrg: () => {},
      retry: () => {},
      logout: () => {},
      identityEpoch: getIdentityEpoch(),
    },
    publish: () => {},
    revealAgents: () => {},
  };
}

const ui = (value: Shell) => (
  <ShellContext.Provider value={value}>
    <ObserveScreen />
  </ShellContext.Provider>
);
async function render(value: Shell) {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(ui(value));
  });
  return tree;
}
const text = (tree: ReturnType<typeof create>) =>
  tree.root
    .findAllByType(Text)
    .map((node) => [node.props.children].flat().join(""))
    .join("\n");

beforeEach(() => {
  mockFontScale = 1;
  alerts.mockReset().mockImplementation(async (id) => (id === "a" ? [firing] : []));
  issues.mockReset().mockImplementation(async (org) => (org?.id === "a" ? issue : none));
  promotions
    .mockReset()
    .mockImplementation(async (org) =>
      org?.id === "a" ? ledger : { promotions: [], truncated: false },
    );
});

it("reads nothing until the tab is shown", async () => {
  const tree = await render(shell(acme, "agents"));
  expect(alerts).not.toHaveBeenCalled();
  expect(issues).not.toHaveBeenCalled();
  expect(promotions).not.toHaveBeenCalled();
  await act(async () => tree.update(ui(shell(acme))));
  expect(alerts).toHaveBeenCalledTimes(1);
  // Leaving and coming back soon does not read again.
  await act(async () => tree.update(ui(shell(acme, "more"))));
  await act(async () => tree.update(ui(shell(acme))));
  expect(alerts).toHaveBeenCalledTimes(1);
  await act(async () => tree.unmount());
});

it("answers whether anything is wrong, with readable times and environment names", async () => {
  const tree = await render(shell(acme));
  expect(text(tree)).toContain("1 alert firing · 1 open issue");
  expect(text(tree)).toContain("Firing · Production");
  expect(text(tree)).toContain("5 min ago");
  expect(text(tree)).not.toContain(seenAt);
  const row = tree.root.findAll((node) =>
    String(node.props.accessibilityLabel).startsWith("Acme TypeError"),
  )[0];
  expect(row.props.accessibilityLabel).toContain(new Date(seenAt).toLocaleString());
  await act(async () => tree.unmount());
});

it("drops everything read for the previous organization, including late answers", async () => {
  let late!: (value: Alert[]) => void;
  let signal!: AbortSignal;
  alerts.mockImplementation((id, next) => {
    if (id !== "a") return Promise.resolve([]);
    signal = next;
    return new Promise((resolve) => {
      late = resolve;
    });
  });
  const tree = await render(shell(acme));
  expect(text(tree)).toContain("Acme TypeError");
  await act(async () => tree.update(ui(shell(beta))));
  expect(signal.aborted).toBe(true);
  await act(async () => late([firing]));
  expect(text(tree)).not.toContain("Acme");
  expect(text(tree)).toContain("All clear");
  expect(alerts.mock.calls.map(([id]) => id)).toEqual(["a", "b"]);
  await act(async () => tree.unmount());
});

it("reads nothing for an organization resolved under another sign-in", async () => {
  const value = shell(acme);
  const tree = await render(value);
  expect(text(tree)).toContain("Acme TypeError");
  alerts.mockClear();
  await act(async () => setSessionToken("fs_someone_else"));
  expect(text(tree)).not.toContain("Acme TypeError");
  expect(alerts).not.toHaveBeenCalled();
  // The owner republishes once it has resolved the new sign-in's membership.
  await act(async () => tree.update(ui(shell(beta))));
  expect(alerts.mock.calls.map(([id]) => id)).toEqual(["b"]);
  await act(async () => {
    tree.unmount();
    setSessionToken(null);
  });
});

it("never claims all clear when something could not be checked", async () => {
  alerts.mockRejectedValue(new ControlPlaneReadError("denied"));
  issues.mockResolvedValue(none);
  const tree = await render(shell(acme));
  expect(text(tree)).not.toContain("All clear");
  expect(text(tree)).toContain("Couldn’t check everything");
  expect(text(tree)).toContain("You don’t have access to alerts");
  await act(async () => tree.unmount());
});

it("shows one calm answer for an organization with nothing deployed", async () => {
  issues.mockRejectedValue(new ControlPlaneReadError("not-set-up"));
  const tree = await render(shell(beta));
  expect(text(tree)).toContain("Nothing to monitor yet");
  expect(text(tree)).not.toMatch(/Couldn’t|All clear|No firing|Nothing was promoted/);
  await act(async () => tree.unmount());
});

it("still shows alerts, promotions and failures before issues are set up", async () => {
  issues.mockRejectedValue(new ControlPlaneReadError("not-set-up"));
  const tree = await render(shell(acme));
  expect(text(tree)).toContain("1 alert firing");
  expect(text(tree)).toContain("No issues yet");
  expect(text(tree)).toContain("v1 · Production");
  await act(async () => tree.unmount());

  promotions.mockRejectedValue(new ControlPlaneReadError("unavailable"));
  const failed = await render(shell(beta));
  expect(text(failed)).toContain("Couldn’t load promotions");
  await act(async () => failed.unmount());

  alerts.mockRejectedValue(new ControlPlaneReadError("unavailable"));
  const unchecked = await render(shell(beta));
  expect(text(unchecked)).toContain("Couldn’t check everything");
  await act(async () => unchecked.unmount());
});

it("puts alerts beside issues only when there is room, without reading again", async () => {
  alerts.mockResolvedValue([firing]);
  issues.mockResolvedValue(issue);
  promotions.mockResolvedValue(ledger);
  const tree = await render(shell(acme));
  const current = () => tree.root.findAll((node) => node.props.testID === "observe-current")[0]!;
  const direction = () => [current().props.style].flat()[0]?.flexDirection;
  const layout = (width: number) =>
    act(async () => current().props.onLayout({ nativeEvent: { layout: { width } } }));

  // The Duo's cover and its unfolded display held upright.
  await layout(553);
  expect(direction()).toBeUndefined();
  // Unfolded and turned: wide enough for two.
  await layout(837);
  expect(direction()).toBe("row");
  await layout(434);
  expect(direction()).toBeUndefined();
  // Large text needs the whole width for each list.
  mockFontScale = 1.6;
  await act(async () => tree.update(ui(shell(acme))));
  await layout(837);
  expect(direction()).toBeUndefined();
  expect(alerts).toHaveBeenCalledTimes(1);
  expect(issues).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("keeps rows marked stale after a dropped connection, and drops them on a refusal", async () => {
  const tree = await render(shell(acme));
  const refresh = () =>
    act(async () => tree.root.findAll((node) => !!node.props.onRefresh)[0]!.props.onRefresh());
  alerts.mockRejectedValue(new Error("offline"));
  issues.mockRejectedValue(new Error("offline"));
  promotions.mockRejectedValue(new Error("offline"));
  await refresh();
  expect(text(tree)).toContain("Last known results");
  expect(text(tree)).toContain("Acme checkout errors");
  expect(text(tree)).toContain("Acme TypeError");
  expect(text(tree)).toContain("v1 · Production");

  alerts.mockRejectedValue(new ControlPlaneReadError("denied"));
  issues.mockRejectedValue(new ControlPlaneReadError("denied"));
  promotions.mockRejectedValue(new ControlPlaneReadError("unauthenticated"));
  await refresh();
  expect(text(tree)).not.toContain("Acme checkout errors");
  expect(text(tree)).not.toContain("Acme TypeError");
  expect(text(tree)).not.toContain("v1 · Production");
  expect(text(tree)).not.toContain("Last known results");
  await act(async () => tree.unmount());
});
