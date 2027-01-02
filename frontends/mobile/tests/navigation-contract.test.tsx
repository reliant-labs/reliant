import * as marked from "@reliantlabs/app-core/navigation";
import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Linking, Text } from "react-native";
import {
  navigationViolations,
  type Observed,
} from "../../../packages/app-core/test/navigation-contract";
import { ForgeSelector } from "../src/components/forge-selector";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { formatDestination, parseDestination, type Destination } from "../src/lib/destinations";
import { listForgeApps, listForgeEnvironments } from "../src/lib/forge-roster";
import { listMyOrganizations } from "../src/lib/organizations";
import { ShellContext, type Shell } from "../src/shell/context";
import { InsightsScreen } from "../src/shell/screens/insights";
import { MoreScreen } from "../src/shell/screens/more";
import { ObserveScreen } from "../src/shell/screens/observe";
import { tabs } from "../src/shell/tabs";

// Native's half of the navigation contract shared with web: with every shared
// label and path marked, what native shows and links to must carry the mark.
jest.mock("@reliantlabs/app-core/navigation", () => {
  // The imported `jest` is not bound yet when this hoisted factory runs.
  /* eslint-disable @typescript-eslint/no-require-imports */
  const globals = require("@jest/globals") as typeof import("@jest/globals");
  const contract =
    require("../../../packages/app-core/test/navigation-contract") as typeof import("../../../packages/app-core/test/navigation-contract");
  /* eslint-enable @typescript-eslint/no-require-imports */
  return contract.markNavigation(globals.jest.requireActual("@reliantlabs/app-core/navigation"));
});
jest.mock("../src/lib/alerts", () => ({
  ...jest.requireActual<object>("../src/lib/alerts"),
  listAlerts: jest.fn(async () => []),
}));
jest.mock("../src/lib/issues", () => ({
  listOrganizationIssues: jest.fn(async () => ({ issues: [], hasMore: false })),
}));
jest.mock("../src/lib/promotions", () => ({
  listOrganizationPromotions: jest.fn(async () => ({ promotions: [], truncated: false })),
}));
jest.mock("../src/lib/forge-roster", () => ({
  listForgeApps: jest.fn(),
  listForgeEnvironments: jest.fn(),
}));
jest.mock("../src/lib/product-overview", () => ({
  getProductOverview: jest.fn(async () => ({
    figures: [{ id: "visitors", title: "Visitors", sql: "SELECT 1", unit: "count", exact: true }],
  })),
  readFigures: jest.fn(async () => [{ label: "Visitors", value: 1 }]),
}));
jest.mock("../src/lib/auth/use-auth", () => ({
  useAuth: () => ({ identity: { authenticated: true, subject: "person" } }),
}));
jest.mock("expo-secure-store", () => ({
  getItemAsync: async () => null,
  setItemAsync: async () => {},
}));
jest.mock("../src/lib/organizations", () => ({ listMyOrganizations: jest.fn() }));
jest.mock("react-native-safe-area-context", () => ({
  useSafeAreaInsets: () => ({ left: 0, right: 0, top: 0, bottom: 0 }),
}));

const APP = "shop";
const org = { id: "o", name: "Org", isDefault: false };
type Tree = ReturnType<typeof create>;
type OpenURL = jest.Spied<typeof Linking.openURL>;

async function render(element: Parameters<typeof create>[0]) {
  let tree!: Tree;
  await act(async () => {
    tree = create(element);
  });
  return tree;
}

const press = (tree: Tree, accessibilityLabel: string) =>
  act(async () => {
    tree.root.findByProps({ accessibilityLabel }).props.onPress();
  });

/** The first accessibility label or text on screen that carries `mark`, else all of them. */
function shown(tree: Tree, mark: string): string {
  const texts = [
    ...tree.root
      .findAll((node) => typeof node.props.accessibilityLabel === "string")
      .map((node) => node.props.accessibilityLabel as string),
    ...tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join("")),
  ];
  return texts.find((text) => text.includes(mark)) ?? texts.join(" | ");
}

/** Presses the web row whose title carries `mark`; returns the org-free path it opens. */
async function linkedPath(tree: Tree, mark: string, openURL: OpenURL): Promise<string | undefined> {
  const link = tree.root.findAll(
    (node) => !!node.props.url && String(node.props.title).includes(mark),
  )[0];
  if (!link) return undefined;
  openURL.mockClear();
  // The row inside the link owns the press.
  await act(async () => {
    link.findAll((node) => !!node.props.onPress)[0].props.onPress();
  });
  const { pathname } = new URL(openURL.mock.calls[0][0]);
  const destination = parseDestination(pathname);
  return destination
    ? formatDestination({ ...destination, orgSegment: undefined } as Destination)
    : pathname;
}

it("builds native's navigation from the shared definition", async () => {
  jest.mocked(listMyOrganizations).mockResolvedValue({ organizations: [org], defaultOrgId: "o" });
  jest.mocked(listForgeApps).mockResolvedValue({ orgId: "o", apps: [APP] });
  jest.mocked(listForgeEnvironments).mockResolvedValue([{ id: "one", name: "One" }]);
  const openURL = jest.spyOn(Linking, "openURL").mockImplementation(async () => {});
  const { navigation } = marked;

  const sidebar = await render(
    <WorkspaceSidebar chats={[]} open={() => {}} onInbox={() => {}} onRuns={() => {}} />,
  );
  const forge = await render(<ForgeSelector org={org} />);
  await press(forge, `${navigation.vulnerabilities.label} and test runs`);
  await press(forge, `App ${APP}`);
  await press(forge, "Environment One");

  const shell: Shell = {
    selected: "more",
    agentsVisible: false,
    trailingInset: 0,
    leadingInset: 0,
    session: {
      status: "ready",
      readOnly: false,
      orgId: org.id,
      organizations: [org],
      organization: org,
      selectOrg: () => {},
      retry: () => {},
      logout: () => {},
      identityEpoch: 0,
    },
    publish: () => {},
    revealAgents: () => {},
  };
  const observe = await render(
    <ShellContext.Provider value={{ ...shell, selected: "observe" }}>
      <ObserveScreen />
    </ShellContext.Provider>,
  );
  const insights = await render(
    <ShellContext.Provider value={{ ...shell, selected: "insights" }}>
      <InsightsScreen />
    </ShellContext.Provider>,
  );
  // Its reads follow one another: apps, environments, then the numbers.
  for (let i = 0; i < 20; i++) await act(async () => new Promise((r) => setTimeout(r, 0)));
  const more = await render(
    <ShellContext.Provider value={shell}>
      <MoreScreen />
    </ShellContext.Provider>,
  );
  // The tab bar and the Observability header are both named from `tabs`.
  const tabName = (id: string) => ({ label: tabs.find((tab) => tab.id === id)!.title });

  const observed: Observed = {
    agents: tabName("agents"),
    observe: tabName("observe"),
    insights: tabName("insights"),
    more: tabName("more"),
    help: { label: shown(more, navigation.help.label) },
    chats: {
      label: shown(sidebar, navigation.chats.label),
      path: formatDestination({ kind: "chats" }),
    },
    inbox: {
      label: shown(sidebar, navigation.inbox.label),
      path: formatDestination({ kind: "inbox" }),
    },
    runs: {
      label: shown(sidebar, navigation.runs.label),
      path: formatDestination({ kind: "runs" }),
    },
    settings: { label: shown(more, navigation.settings.label) },
    alerts: { label: shown(observe, navigation.alerts.label) },
    issues: { label: shown(observe, navigation.issues.records) },
    releases: {
      label: shown(observe, navigation.releases.records),
      path: formatDestination({ kind: "releases", app: APP }),
    },
    vulnerabilities: {
      label: shown(forge, navigation.vulnerabilities.label),
      path: formatDestination({ kind: "vulnerabilities", app: APP }),
    },
    "test-runs": {
      label: shown(forge, navigation["test-runs"].label),
      path: formatDestination({ kind: "test-runs", app: APP }),
    },
    analytics: {
      label: shown(insights, navigation.analytics.label),
      path: formatDestination({ kind: "analytics", app: APP }),
    },
  };
  observed.analytics!.path = await linkedPath(insights, navigation.analytics.label, openURL);
  observed.settings!.path = await linkedPath(more, navigation.settings.label, openURL);
  observed.alerts!.path = await linkedPath(observe, navigation.alerts.label, openURL);
  observed.issues!.path = await linkedPath(observe, navigation.issues.records, openURL);

  expect(navigationViolations("native", marked, observed, APP)).toEqual([]);
  await act(async () => {
    for (const tree of [sidebar, observe, forge, insights, more]) tree.unmount();
  });
});
