import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { notifyManager } from "@tanstack/react-query";
import { ActionSheetIOS, Linking, Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";
import { getIdentityEpoch } from "../src/lib/auth/session-token";
import { ControlPlaneReadError } from "../src/lib/control-plane-read";
import { listForgeApps, listForgeEnvironments } from "../src/lib/forge-roster";
import { parseInsightsView } from "../src/lib/insights-view";
import {
  getProductOverview,
  readFigures,
  readTopEvents,
  readTrend,
} from "../src/lib/product-overview";
import { ShellContext, type Shell } from "../src/shell/context";
import { InsightsScreen } from "../src/shell/screens/insights";

const mockStore = new Map<string, string>();
jest.mock("expo-secure-store", () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 1,
  getItemAsync: async (key: string) => mockStore.get(key) ?? null,
  setItemAsync: async (key: string, value: string) => void mockStore.set(key, value),
}));
jest.mock("../src/lib/forge-roster", () => ({
  listForgeApps: jest.fn(),
  listForgeEnvironments: jest.fn(),
}));
jest.mock("../src/lib/product-overview", () => ({
  getProductOverview: jest.fn(),
  readFigures: jest.fn(),
  readTopEvents: jest.fn(),
  readTrend: jest.fn(),
}));
jest.mock("../src/lib/auth/use-auth", () => ({
  useAuth: () => ({ identity: { authenticated: true, subject: "person" } }),
}));
jest.mock("react-native-safe-area-context", () => ({
  useSafeAreaInsets: () => ({ left: 0, right: 0, top: 0, bottom: 0 }),
}));
notifyManager.setScheduler((callback) => callback());

const apps = jest.mocked(listForgeApps);
const environments = jest.mocked(listForgeEnvironments);
const overview = jest.mocked(getProductOverview);
const figures = jest.mocked(readFigures);
const events = jest.mocked(readTopEvents);
const trend = jest.mocked(readTrend);
const acme = { id: "a", name: "Acme", isDefault: true };
const beta = { id: "b", name: "Beta", isDefault: false };
const panel = (id: string, title: string, unit = "count") => ({
  id,
  title,
  sql: `SELECT ${id}`,
  trendSql: `SELECT ${id} by day`,
  unit,
  exact: unit === "count",
});

function shell(organization = acme, selected: Shell["selected"] = "insights"): Shell {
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
    <InsightsScreen />
  </ShellContext.Provider>
);

let tree: ReactTestRenderer;
const settle = async () => {
  for (let i = 0; i < 12; i++) await act(async () => new Promise((r) => setTimeout(r, 0)));
};
async function show(value = shell()) {
  await act(async () => {
    tree = create(ui(value));
  });
  await settle();
}
const text = () =>
  tree.root
    .findAllByType(Text)
    .map((node) => [node.props.children].flat().join(""))
    .join("\n");
const press = async (accessibilityLabel: string) => {
  await act(async () => {
    tree.root
      .find((n) => n.props.accessibilityLabel === accessibilityLabel && !!n.props.onPress)
      .props.onPress();
  });
  await settle();
};
const fail = (kind: ControlPlaneReadError["kind"]) => async () => {
  throw new ControlPlaneReadError(kind);
};

beforeEach(() => {
  mockStore.clear();
  apps.mockReset().mockResolvedValue({ orgId: "a", apps: ["blog", "shop"] });
  environments.mockReset().mockResolvedValue([
    { id: "e-dev", name: "dev" },
    { id: "e-prod", name: "prod" },
  ]);
  overview.mockReset().mockResolvedValue({
    figures: [
      panel("visitors", "Visitors"),
      panel("active", "Active users"),
      panel("conversion", "Visit → sign-up", "percent"),
    ],
    topEvents: panel("top-features", "Top features"),
  });
  figures.mockReset().mockImplementation(async (_scope, _days, { id }) =>
    id === "active"
      ? [
          { label: "Active users", value: 312 },
          { label: "DAU", value: 41 },
          { label: "MAU", value: null },
        ]
      : [{ label: id, value: id === "conversion" ? 0.042 : 1284 }],
  );
  events.mockReset().mockResolvedValue([{ name: "order_created", people: 1, events: 1240 }]);
  trend.mockReset().mockResolvedValue([
    { at: Date.UTC(2027, 0, 1), value: 3, partial: false },
    { at: Date.UTC(2027, 0, 2), value: null, partial: true },
  ]);
});
afterEach(async () => {
  await act(async () => tree.unmount());
  jest.restoreAllMocks();
});

it("shows web's figures for production without asking for an app first", async () => {
  await show();
  expect(overview).toHaveBeenCalledWith(
    { orgId: "a", project: "blog", environmentId: "e-prod" },
    expect.anything(),
  );
  const shown = text();
  // The same formatting as web: a count in full, a rate as a percentage.
  expect(shown).toContain("1,284");
  expect(shown).toContain("4.2%");
  // Missing is not zero.
  expect(shown).toContain("Daily 41\nMonthly —");
  expect(shown).toContain("order_created\n1 person · 1,240 times");
  const chart = tree.root.findAll(
    (n) =>
      n.props.accessibilityRole === "image" && /^Visitors by day/.test(n.props.accessibilityLabel),
  );
  expect(chart[0].props.accessibilityLabel).toMatch(/Highest 3 on Jan 1/);
});

it("reads nothing until the tab is shown, or for another organization's screen", async () => {
  await show(shell(acme, "agents"));
  expect(apps).not.toHaveBeenCalled();
  await act(async () => tree.update(ui(shell())));
  await settle();
  expect(text()).toContain("1,284");
  let answer!: () => void;
  apps.mockImplementation(
    () => new Promise((resolve) => (answer = () => resolve({ orgId: "b", apps: [] }))),
  );
  await act(async () => tree.update(ui(shell(beta))));
  await settle();
  expect(text()).not.toContain("1,284");
  answer();
  await settle();
  expect(text()).toContain("No apps yet");
});

it("remembers the app, environment and range on this phone", async () => {
  const sheet = jest.spyOn(ActionSheetIOS, "showActionSheetWithOptions");
  sheet.mockImplementation((options, done) => done(options.options.indexOf("shop")));
  await show();
  await press("App: blog");
  sheet.mockImplementation((options, done) => done(options.options.indexOf("dev")));
  await press("Environment: prod");
  await press("Last 30 days");
  await act(async () => tree.unmount());
  overview.mockClear();
  figures.mockClear();
  await show();
  expect(overview).toHaveBeenCalledTimes(1);
  expect(overview.mock.calls[0][0]).toMatchObject({ project: "shop", environmentId: "e-dev" });
  expect(new Set(figures.mock.calls.map(([, days]) => days))).toEqual(new Set([30]));
  // Gone since: fall back rather than show nothing.
  await act(async () => tree.unmount());
  apps.mockResolvedValue({ orgId: "a", apps: ["blog"] });
  await show();
  expect(overview.mock.lastCall?.[0]).toMatchObject({ project: "blog", environmentId: "e-dev" });
  expect(parseInsightsView("not json")).toEqual({ days: 7 });
  expect(parseInsightsView('{"days":365,"app":4}')).toEqual({ days: 7 });
});

it("opens the same app, environment and range on the web", async () => {
  const openURL = jest.spyOn(Linking, "openURL").mockImplementation(async () => {});
  await show();
  await press("Last 24 hours");
  // A day's bar needs whole days.
  expect(trend.mock.calls.every(([, days]) => days !== 1)).toBe(true);
  const link = tree.root.find((n) => n.props.accessibilityRole === "link" && !!n.props.onPress);
  await act(async () => link.props.onPress());
  expect(openURL).toHaveBeenCalledWith(
    "https://app.reliantlabs.io/o/a/apps/blog/analytics?env=prod&range=24h",
  );
});

it("tells no data, no access and a failure apart", async () => {
  figures.mockResolvedValue([{ label: "Visitors", value: 0 }]);
  events.mockResolvedValue([]);
  await show();
  expect(text()).toContain("Nothing in the last 7 days");
  await press("Last 30 days");
  expect(text()).toContain("No analytics yet");
  await act(async () => tree.unmount());

  overview.mockImplementation(fail("not-set-up"));
  await show();
  expect(text()).toContain("No analytics yet");
  await act(async () => tree.unmount());

  overview.mockImplementation(fail("denied"));
  await show();
  expect(text()).toContain("You don’t have access to analytics for blog");
  expect(text()).not.toContain("Try again");
  await act(async () => tree.unmount());

  apps.mockImplementation(fail("denied"));
  await show();
  expect(text()).toContain("You don’t have access to this organization’s apps");
});

it("keeps the other numbers when one can't be read, after one more try", async () => {
  jest.useFakeTimers({ doNotFake: ["setImmediate", "queueMicrotask", "nextTick"] });
  try {
    figures.mockImplementation(async (_scope, _days, { id }) => {
      if (id === "visitors") throw new ControlPlaneReadError("unavailable");
      return [{ label: id, value: 312 }];
    });
    await act(async () => {
      tree = create(ui(shell()));
    });
    await act(async () => jest.advanceTimersByTimeAsync(3_000));
    expect(text()).toContain("Visitors\nCouldn’t load");
    expect(text()).toContain("312");
    expect(figures.mock.calls.filter(([, , { id }]) => id === "visitors")).toHaveLength(2);
  } finally {
    jest.useRealTimers();
  }
});
