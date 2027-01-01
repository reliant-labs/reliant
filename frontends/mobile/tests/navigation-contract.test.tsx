import * as marked from "@reliantlabs/app-core/navigation";
import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Linking, Text } from "react-native";
import {
  navigationViolations,
  type Observed,
} from "../../../packages/app-core/test/navigation-contract";
import { ForgeSelector } from "../src/components/forge-selector";
import { OrganizationAlerts } from "../src/components/organization-alerts";
import { OrganizationIssues } from "../src/components/organization-issues";
import { OrganizationPromotions } from "../src/components/organization-promotions";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { formatDestination, parseDestination, type Destination } from "../src/lib/destinations";
import { listForgeApps, listForgeEnvironments } from "../src/lib/forge-roster";
import { listMyOrganizations } from "../src/lib/organizations";
import { ShellContext, type Shell } from "../src/shell/context";
import { InsightsScreen } from "../src/shell/screens/insights";
import { MoreScreen } from "../src/shell/screens/more";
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
jest.mock("../src/lib/forge-roster", () => ({
  listForgeApps: jest.fn(),
  listForgeEnvironments: jest.fn(),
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

/** Opens a collapsed panel by pressing its one disclosure button. */
const expand = (tree: Tree) =>
  act(async () => {
    tree.root
      .findAll(
        (node) => node.props.accessibilityState?.expanded === false && !!node.props.onPress,
      )[0]
      .props.onPress();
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

/** Presses the panel's browser link and returns the org-free path it opens. */
async function linkedPath(tree: Tree, openURL: OpenURL): Promise<string | undefined> {
  const link = tree.root.findAll(
    (node) => typeof node.props.label === "string" && node.props.label.endsWith("in browser"),
  )[0];
  if (!link) return undefined;
  openURL.mockClear();
  await act(async () => {
    link.props.onPress();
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
    <WorkspaceSidebar
      chats={[]}
      open={() => {}}
      onInbox={() => {}}
      onRuns={() => {}}
      onSettings={() => {}}
    />,
  );
  const alerts = await render(<OrganizationAlerts org={org} />);
  const issues = await render(<OrganizationIssues org={org} />);
  const promotions = await render(<OrganizationPromotions org={org} />);
  const forge = await render(<ForgeSelector org={org} />);
  await press(forge, "Forge app and environment");
  await press(forge, `App ${APP}`);
  await press(forge, "Environment One");
  await expand(alerts);
  await expand(issues);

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
    openObservability: () => {},
  };
  const insights = await render(
    <ShellContext.Provider value={shell}>
      <InsightsScreen />
    </ShellContext.Provider>,
  );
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
    settings: {
      label: shown(sidebar, navigation.settings.label),
      path: formatDestination({ kind: "settings" }),
    },
    alerts: { label: shown(alerts, navigation.alerts.label) },
    issues: { label: shown(issues, navigation.issues.records) },
    releases: {
      label: shown(promotions, navigation.releases.records),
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
  observed.alerts!.path = await linkedPath(alerts, openURL);
  observed.issues!.path = await linkedPath(issues, openURL);

  expect(navigationViolations("native", marked, observed, APP)).toEqual([]);
  await act(async () => {
    for (const tree of [sidebar, alerts, issues, promotions, forge, insights, more]) tree.unmount();
  });
});
