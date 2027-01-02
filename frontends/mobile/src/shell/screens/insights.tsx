import { navigation } from "@reliantlabs/app-core/navigation";
import {
  QueryClientProvider,
  useQueries,
  useQuery,
  useQueryClient,
  type UseQueryResult,
} from "@tanstack/react-query";
import { useEffect, useState, useSyncExternalStore, type ReactNode } from "react";
import { StyleSheet, useWindowDimensions, View } from "react-native";
import { Action } from "../../components/action";
import { getIdentityEpoch, onSessionTokenChange } from "../../lib/auth/session-token";
import { useAuth } from "../../lib/auth/use-auth";
import { ControlPlaneReadError, type EnvironmentScope } from "../../lib/control-plane-read";
import { formatDestination } from "../../lib/destinations";
import {
  listForgeApps,
  listForgeEnvironments,
  type ForgeEnvironment,
} from "../../lib/forge-roster";
import { INSIGHTS_RANGES, useInsightsView, type InsightsDays } from "../../lib/insights-view";
import { useLargeText } from "../../lib/large-text";
import type { Organization } from "../../lib/organizations";
import {
  getProductOverview,
  readFigures,
  readTopEvents,
  type ProductOverview,
} from "../../lib/product-overview";
import { createQueryClient } from "../../lib/query-client";
import { usePalette } from "../../lib/theme";
import { useShell, type ShellSession } from "../context";
import { FigureCard, RangeControl, TopEvents } from "./insights-parts";
import {
  ChoiceControl,
  Note,
  OrganizationControl,
  Row,
  Screen,
  Section,
  WebRow,
  WithSession,
} from "./parts";
import { webOrgUrl, WEB } from "./web";

const ANALYTICS = navigation.analytics.label;
/** The figures sit in one row from this width, measured in default text. */
const ONE_ROW = 700;
const STALE_MS = 60_000;
// Web's default: the question is almost always about production.
const DEFAULT_ENVIRONMENTS = ["prod", "production"];

export function InsightsScreen() {
  const shell = useShell();
  const session = shell?.session;
  const organization = session?.status === "ready" ? session.organization : undefined;
  const epoch = useSyncExternalStore(onSessionTokenChange, getIdentityEpoch, getIdentityEpoch);
  if (session && organization && session.identityEpoch === epoch)
    return (
      // Keyed by sign-in and organization: nothing read for one is ever shown
      // for another.
      <Scoped key={`${epoch}:${organization.id}`}>
        <Console org={organization} session={session} shown={shell?.selected === "insights"} />
      </Scoped>
    );
  return (
    <Screen>
      <WithSession>
        {(ready) => (
          <>
            <OrganizationControl session={ready} />
            <Note>
              {ready.readOnly
                ? "This preview sign-in can’t read analytics."
                : "There is no organization console for this account."}
            </Note>
          </>
        )}
      </WithSession>
    </Screen>
  );
}

/** Results live and die with one sign-in's view of one organization. */
function Scoped({ children }: { children: ReactNode }) {
  const [client] = useState(createQueryClient);
  useEffect(
    () => () => {
      void client.cancelQueries();
      client.clear();
    },
    [client],
  );
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

type Kind = ControlPlaneReadError["kind"];
const kindOf = (error: unknown): Kind | undefined =>
  error ? (error instanceof ControlPlaneReadError ? error.kind : "unavailable") : undefined;

/** Only a transport failure may leave earlier numbers up: a refusal must not. */
function settled<T>(query: UseQueryResult<T>): { data?: T; error?: Kind } {
  const error = kindOf(query.error);
  return { data: error && error !== "unavailable" ? undefined : query.data, error };
}

// A busy server refuses at once and asks for another try shortly.
const retry = (failures: number, error: Error) =>
  failures < 1 && error instanceof ControlPlaneReadError && error.kind === "unavailable";
const reading = { staleTime: STALE_MS, refetchOnWindowFocus: true, retry, retryDelay: 1_000 };

function Console({
  org,
  session,
  shown,
}: {
  org: Organization;
  session: ShellSession;
  shown: boolean;
}) {
  const client = useQueryClient();
  const subject = useAuth().identity.subject ?? "";
  const { view, change, ready } = useInsightsView(subject, org.id);
  const [pulled, setPulled] = useState(false);
  const apps = useQuery({
    ...reading,
    queryKey: ["apps"],
    queryFn: ({ signal }) =>
      listForgeApps({ organizations: session.organizations, defaultOrgId: "" }, org.id, signal),
    enabled: shown && ready,
  });
  const roster = settled(apps);
  const names = roster.data?.apps ?? [];
  // The remembered app may have been deleted since.
  const app = ready ? (names.find((name) => name === view.app) ?? names[0]) : undefined;
  const environments = useQuery({
    ...reading,
    queryKey: ["environments", app],
    queryFn: ({ signal }) => listForgeEnvironments(roster.data!, app!, signal),
    enabled: shown && !!app,
  });
  const places = settled(environments);
  const environment = chooseEnvironment(places.data ?? [], view.environment);
  const problem =
    roster.error && !roster.data ? roster.error : places.data ? undefined : places.error;
  const refresh = () => {
    setPulled(true);
    void client.refetchQueries({ type: "active" }).finally(() => setPulled(false));
  };
  const noApps = roster.data && names.length === 0;
  return (
    <Screen wide refreshing={pulled} onRefresh={refresh}>
      <View style={styles.scope}>
        <OrganizationControl session={session} />
        {app ? (
          <ChoiceControl
            name="App"
            label={app}
            hint="Changes which app’s numbers are shown"
            icon="square.stack.3d.up"
            options={names.map((name) => ({ id: name, label: name }))}
            selected={app}
            onSelect={(name) => change({ app: name })}
          />
        ) : null}
        {environment ? (
          <ChoiceControl
            name="Environment"
            label={environment.name}
            hint="Changes which environment’s numbers are shown"
            icon="slider.horizontal.3"
            options={places.data!.map(({ name }) => ({ id: name, label: name }))}
            selected={environment.name}
            onSelect={(name) => change({ app, environment: name })}
          />
        ) : null}
      </View>
      {problem ? (
        <Problem kind={problem} subject="this organization’s apps" retry={refresh} />
      ) : noApps ? (
        <Empty
          title="No apps yet"
          body="Deploy an app with Reliant and its visitors, sign-ups and events show up here."
          link={<WebRow title="Open apps on the web" url={appsUrl(org)} />}
        />
      ) : places.data && !environment ? (
        <Empty
          title={`${app} isn’t deployed yet`}
          body="Numbers start once it is running in an environment."
          link={<WebRow title="Open apps on the web" url={appsUrl(org)} />}
        />
      ) : app && environment ? (
        <Overview
          key={`${app}:${environment.id}`}
          scope={{ orgId: org.id, project: app, environmentId: environment.id }}
          environment={environment.name}
          days={view.days}
          setDays={(days) => change({ days })}
          shown={shown}
          refresh={refresh}
        />
      ) : (
        <Note>Loading apps…</Note>
      )}
    </Screen>
  );
}

function chooseEnvironment(all: ForgeEnvironment[], remembered?: string) {
  for (const name of [remembered, ...DEFAULT_ENVIRONMENTS]) {
    const match = all.find((environment) => environment.name === name);
    if (match) return match;
  }
  return all[0];
}

const appsUrl = (org: Organization) => webOrgUrl(org.id, "/projects?show=apps");

function webUrl({ orgId, project }: EnvironmentScope, environment: string, days: InsightsDays) {
  try {
    const path = formatDestination({ kind: "analytics", app: project, orgSegment: orgId });
    const range = days === 1 ? "24h" : `${days}d`;
    return `${WEB}${path}?env=${encodeURIComponent(environment)}&range=${range}`;
  } catch {
    // A name this build can't put in a link still has its place on the web.
    return webOrgUrl(orgId, "/projects?show=apps");
  }
}

function Overview({
  scope,
  environment,
  days,
  setDays,
  shown,
  refresh,
}: {
  scope: EnvironmentScope;
  environment: string;
  days: InsightsDays;
  setDays: (days: InsightsDays) => void;
  shown: boolean;
  refresh: () => void;
}) {
  const { project: app, environmentId } = scope;
  const overview = settled(
    useQuery<ProductOverview>({
      ...reading,
      queryKey: ["overview", app, environmentId],
      queryFn: ({ signal }) => getProductOverview(scope, signal),
      enabled: shown,
    }),
  );
  const specs = overview.data?.figures ?? [];
  const figures = useQueries({
    queries: specs.map((panel) => ({
      ...reading,
      queryKey: ["figures", app, environmentId, days, panel],
      queryFn: ({ signal }: { signal: AbortSignal }) => readFigures(scope, days, panel, signal),
      enabled: shown,
    })),
  }).map(settled);
  const topEvents = overview.data?.topEvents;
  const events = settled(
    useQuery({
      ...reading,
      queryKey: ["events", app, environmentId, days, topEvents],
      queryFn: ({ signal }) => readTopEvents(scope, days, topEvents!, signal),
      enabled: shown && !!topEvents,
    }),
  );
  const { fontScale } = useWindowDimensions();
  const large = useLargeText();
  const [width, setWidth] = useState(0);
  const columns = width / Math.max(1, fontScale) >= ONE_ROW ? specs.length : large ? 1 : 2;

  const web = (
    <WebRow
      title={`Open ${ANALYTICS} on the web`}
      subtitle="Funnels, session replays and experiments"
      url={webUrl(scope, environment, days)}
    />
  );
  const reads = [...figures, ...(topEvents ? [events] : [])];
  // One answer for the whole screen, not the same refusal on every card.
  const refusal = [overview, ...reads].find((read) => read.error && read.error !== "unavailable");
  const failed =
    refusal?.error ??
    (overview.error && !overview.data
      ? overview.error
      : reads.length && reads.every((read) => read.error && !read.data)
        ? "unavailable"
        : undefined);
  if (failed === "not-set-up") return <NothingRecorded app={app} link={web} />;
  if (failed)
    return (
      <>
        <Problem kind={failed} subject={`analytics for ${app}`} retry={refresh} />
        <Section>{web}</Section>
      </>
    );
  if (!overview.data) return <Note>Loading analytics…</Note>;
  if (!reads.length)
    return (
      <Empty
        title="These numbers aren’t in the app yet"
        body={`${app} has an Overview this version can’t read. It is on the web.`}
        link={web}
      />
    );
  const nothing =
    reads.every((read) => read.data) &&
    figures.every((read) => read.data!.every((figure) => !figure.value)) &&
    !events.data?.length;
  const stale = [overview, ...reads].some((read) => read.error && read.data);
  return (
    <>
      <RangeControl options={INSIGHTS_RANGES} days={days} onChange={setDays} />
      {nothing ? (
        days === 30 ? (
          <NothingRecorded app={app} link={web} />
        ) : (
          <Empty
            title={`Nothing in the last ${days === 1 ? "24 hours" : `${days} days`}`}
            body={`No visits, sign-ins or events from ${app} in ${environment}. Try a longer range.`}
            link={web}
          />
        )
      ) : (
        <>
          {stale ? <Note>Some numbers couldn’t be updated and may be out of date.</Note> : null}
          <View
            testID="insights-figures"
            onLayout={(event) => setWidth(event.nativeEvent.layout.width)}
            style={styles.figures}
          >
            {specs.map((panel, index) => (
              <FigureCard
                key={panel.id}
                scope={scope}
                days={days}
                panel={panel}
                read={figures[index]}
                shown={shown}
                columns={columns}
              />
            ))}
          </View>
          {specs.length ? (
            <Note>
              {[
                days > 1 ? "Each bar is one day (UTC); a faded bar is part of a day." : "",
                specs.some((panel) => panel.id === "visitors")
                  ? "Someone who visits on two days counts as two visitors."
                  : "",
              ]
                .filter(Boolean)
                .join(" ")}
            </Note>
          ) : null}
          {topEvents ? <TopEvents read={events} app={app} /> : null}
          <Section>{web}</Section>
        </>
      )}
    </>
  );
}

function Empty({ title, body, link }: { title: string; body: string; link: ReactNode }) {
  return (
    <>
      <Section>
        <Row title={title} subtitle={body} />
      </Section>
      <Section>{link}</Section>
    </>
  );
}

/** Nothing ever arrived, as far as these numbers can see: say how it starts. */
function NothingRecorded({ app, link }: { app: string; link: ReactNode }) {
  return (
    <Empty
      title="No analytics yet"
      body={`Analytics is on by default for apps on Reliant Cloud, so visits and sign-ins to ${app} show up here as they happen. To see what people do in it, ask an agent to record product events.`}
      link={link}
    />
  );
}

function Problem({ kind, subject, retry }: { kind: Kind; subject: string; retry: () => void }) {
  const c = usePalette();
  if (kind === "denied")
    return (
      <Section>
        <Row
          title={`You don’t have access to ${subject}`}
          subtitle="Ask an organization admin to give you access."
        />
      </Section>
    );
  const signedOut = kind === "unauthenticated" || kind === "session-changed";
  return (
    <Section>
      <Row
        title={signedOut ? "Your session is unavailable" : `Couldn’t load ${subject}`}
        subtitle={
          signedOut ? "Sign in again to see this." : "Nothing was lost. Try again in a moment."
        }
      />
      <Action colors={c} label="Try again" onPress={retry} />
    </Section>
  );
}

const styles = StyleSheet.create({
  scope: { flexDirection: "row", flexWrap: "wrap", alignItems: "center", gap: 8 },
  figures: { flexDirection: "row", flexWrap: "wrap", margin: -5 },
});
