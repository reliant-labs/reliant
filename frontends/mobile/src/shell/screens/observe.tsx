import { navigation } from "@reliantlabs/app-core/navigation";
import { useState, useSyncExternalStore } from "react";
import { StyleSheet, Text, useWindowDimensions, View } from "react-native";
import { ForgeSelector } from "../../components/forge-selector";
import { NativeIcon } from "../../components/native-icon";
import { alertsBrowserUrl, listAlerts, type Alert } from "../../lib/alerts";
import { getIdentityEpoch, onSessionTokenChange } from "../../lib/auth/session-token";
import type { ControlPlaneReadError } from "../../lib/control-plane-read";
import { formatDestination } from "../../lib/destinations";
import { listOrganizationIssues, type Issue, type IssuePage } from "../../lib/issues";
import type { Organization } from "../../lib/organizations";
import { listOrganizationPromotions, type Promotion } from "../../lib/promotions";
import { usePalette } from "../../lib/theme";
import { useShell, type ShellSession } from "../context";
import { Note, OrganizationControl, Row, Screen, Section, WebRow, WithSession } from "./parts";
import { clockTime, exactTime, timeAgo } from "./time";
import { useScopedRead, type ScopedRead } from "./use-scoped-read";
import { webOrgUrl, WEB } from "./web";

const capitalized = (word: string) => word.charAt(0).toUpperCase() + word.slice(1);
const ALERTS = navigation.alerts.label;
const ISSUES = capitalized(navigation.issues.records);
const PROMOTIONS = `Recent ${navigation.releases.records}`;
/** Alerts and issues sit side by side from this width, measured in default text. */
const TWO_COLUMNS = 700;
const count = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`;

export function ObserveScreen() {
  const shell = useShell();
  const session = shell?.session;
  const organization = session?.status === "ready" ? session.organization : undefined;
  const epoch = useSyncExternalStore(onSessionTokenChange, getIdentityEpoch, getIdentityEpoch);
  if (session && organization && session.identityEpoch === epoch)
    return (
      // Keyed by sign-in and organization: nothing read for one is ever shown
      // for another.
      <Console
        key={`${epoch}:${organization.id}`}
        org={organization}
        session={session}
        shown={shell?.selected === "observe"}
      />
    );
  return (
    <Screen>
      <WithSession>
        {(ready) => (
          <>
            <OrganizationControl session={ready} />
            <Note>
              {ready.readOnly
                ? "This preview sign-in can’t read alerts, issues or promotions."
                : "There is no organization console for this account."}
            </Note>
          </>
        )}
      </WithSession>
    </Screen>
  );
}

function Console({
  org,
  session,
  shown,
}: {
  org: Organization;
  session: ShellSession;
  shown: boolean;
}) {
  const alerts = useScopedRead(shown, (signal) => listAlerts(org.id, signal));
  const issues = useScopedRead(shown, (signal) => listOrganizationIssues(org, signal));
  const promotions = useScopedRead(shown, (signal) => listOrganizationPromotions(org, signal));
  // Nothing was ever deployed or reported here: one answer, not three empty lists.
  const empty =
    issues.error === "not-set-up" &&
    !alerts.error &&
    alerts.data?.length === 0 &&
    !promotions.error &&
    promotions.data?.promotions.length === 0;
  const refreshing = [alerts, issues, promotions].some((read) => read.loading && !!read.data);
  const name = org.name || org.id;
  const { fontScale } = useWindowDimensions();
  const [width, setWidth] = useState(0);
  const sideBySide = width / Math.max(1, fontScale) >= TWO_COLUMNS;
  // Names only from what is already loaded: no request exists just to label a row.
  const environments = new Map(
    promotions.data?.promotions.map((p) => [p.environmentId, p.environment]),
  );
  return (
    <Screen
      wide
      refreshing={refreshing}
      onRefresh={() => {
        alerts.refresh();
        issues.refresh();
        promotions.refresh();
      }}
    >
      <OrganizationControl session={session} />
      <Health alerts={alerts} issues={issues} organization={name} />
      {empty ? (
        <Section>
          <WebRow title="Open apps on the web" url={webOrgUrl(org.id, "/projects?show=apps")} />
        </Section>
      ) : (
        <>
          {/* One tree for both layouts: turning the phone never remounts a list. */}
          <View
            testID="observe-current"
            onLayout={(event) => setWidth(event.nativeEvent.layout.width)}
            style={sideBySide ? styles.sideBySide : styles.stacked}
          >
            <View style={sideBySide && styles.half}>
              <Alerts org={org} read={alerts} environments={environments} />
            </View>
            <View style={sideBySide && styles.half}>
              <Issues org={org} read={issues} />
            </View>
          </View>
          <Promotions org={org} read={promotions} />
        </>
      )}
      <Section>
        <View style={styles.forge}>
          <ForgeSelector
            key={org.id}
            org={org}
            heading={{
              title: `${navigation.vulnerabilities.label} and test runs`,
              detail: "Choose an app and environment to see them. Your choice isn’t saved.",
            }}
          />
        </View>
      </Section>
    </Screen>
  );
}

/** The first thing on the tab: is anything wrong, and what was looked at. */
function Health({
  alerts,
  issues,
  organization,
}: {
  alerts: ScopedRead<Alert[]>;
  issues: ScopedRead<IssuePage>;
  organization: string;
}) {
  const c = usePalette();
  const firing = alerts.data?.filter((alert) => alert.state === "firing").length ?? 0;
  const pending = (alerts.data?.length ?? 0) - firing;
  // A resolved or ignored issue is not something wrong now.
  const open =
    issues.data?.issues.filter((issue) => issue.status !== "resolved" && issue.status !== "ignored")
      .length ?? 0;
  const more = !!issues.data?.hasMore;
  const notSetUp = issues.error === "not-set-up";
  const unchecked = [
    (alerts.error || !alerts.data) && ALERTS.toLowerCase(),
    // With more pages than were read, none open here is not none open.
    !notSetUp && (issues.error || !issues.data || (more && !open)) && ISSUES.toLowerCase(),
  ].filter(Boolean);
  const checking = alerts.loading || issues.loading;
  const found = [
    firing ? `${count(firing, "alert")} firing` : "",
    open ? `${open}${more ? "+" : ""} open ${open === 1 && !more ? "issue" : "issues"}` : "",
  ].filter(Boolean);
  // "All clear" is a claim, so it needs both reads to have just succeeded.
  const clear = !found.length && !unchecked.length;
  // Not "All clear" either: nothing here is being watched yet.
  const idle = clear && notSetUp && !pending;
  const tone = found.length ? c.danger : idle ? c.quiet : clear ? c.success : c.attention;
  const title = found.length
    ? found.join(" · ")
    : idle
      ? "Nothing to monitor yet"
      : clear
        ? pending
          ? `Nothing firing · ${pending} pending`
          : "All clear"
        : checking
          ? "Checking…"
          : "Couldn’t check everything";
  const at = alerts.checkedAt && issues.checkedAt ? issues.checkedAt : undefined;
  const detail = [
    unchecked.length && !checking ? `Couldn’t check ${unchecked.join(" or ")}.` : "",
    idle
      ? "Alerts and issues show up here once an app you deploy with Reliant starts reporting."
      : `Current ${ALERTS.toLowerCase()} and the last 24 hours of ${ISSUES.toLowerCase()}, all environments.`,
    at ? `Checked ${clockTime(at)}.` : "",
  ]
    .filter(Boolean)
    .join(" ");
  return (
    <View
      accessible
      accessibilityLabel={`${title}. ${detail} ${organization}.`}
      accessibilityLiveRegion="polite"
      style={[styles.health, { backgroundColor: c.rail, borderColor: tone }]}
    >
      <NativeIcon
        name={
          found.length
            ? "exclamationmark.triangle.fill"
            : idle
              ? "square.stack.3d.up"
              : clear
                ? "checkmark.circle.fill"
                : "questionmark.circle"
        }
        size={28}
        color={tone}
      />
      <View style={styles.copy}>
        <Text style={[styles.healthTitle, { color: c.ink }]}>{title}</Text>
        <Text style={[styles.meta, { color: c.quiet }]}>{detail}</Text>
      </View>
    </View>
  );
}

function problem(error: ControlPlaneReadError["kind"], subject: string): string {
  if (error === "denied") return `You don’t have access to ${subject} for this organization.`;
  if (error === "unauthenticated" || error === "session-changed")
    return "Your session is unavailable.";
  if (error === "not-set-up") return `No ${subject} yet`;
  if (error === "not-configured") return "Alerting isn’t set up for this organization.";
  return `Couldn’t load ${subject}. Pull down to try again.`;
}

/** Loading, failure and stale notices, the same for every list. */
function State<T>({ read, subject }: { read: ScopedRead<T>; subject: string }) {
  if (read.error)
    return (
      <>
        <Row title={problem(read.error, subject)} />
        {read.data ? <Row title="Last known results · May be out of date" /> : null}
      </>
    );
  return !read.data && read.loading ? <Row title={`Loading ${subject}…`} /> : null;
}

function Alerts({
  org,
  read,
  environments,
}: {
  org: Organization;
  read: ScopedRead<Alert[]>;
  environments: ReadonlyMap<string, string>;
}) {
  const c = usePalette();
  const url = alertsBrowserUrl(org);
  const rows = [...(read.data ?? [])].sort(
    (a, b) => Number(b.state === "firing") - Number(a.state === "firing"),
  );
  return (
    <Section title={ALERTS} detail="All environments" scope={org.name || org.id}>
      <State read={read} subject={ALERTS.toLowerCase()} />
      {read.data && !rows.length && !read.error ? (
        <Row title="No firing or pending alerts" />
      ) : null}
      {rows.map((alert, index) => {
        const firing = alert.state === "firing";
        const where = alert.envId
          ? (environments.get(alert.envId) ?? `Environment ${alert.envId}`)
          : "Organization";
        return (
          <Row
            key={`${alert.fingerprint}-${index}`}
            icon={{
              name: firing ? "exclamationmark.triangle.fill" : "clock",
              color: firing ? c.danger : c.attention,
            }}
            title={alert.rule}
            subtitle={`${firing ? "Firing" : "Pending"} · ${where}`}
          />
        );
      })}
      {url ? <WebRow title={`Open ${ALERTS.toLowerCase()} on the web`} url={url} /> : null}
    </Section>
  );
}

const issueStatus: Record<Issue["status"], string> = {
  new: "New",
  unresolved: "Unresolved",
  resolved: "Resolved",
  regressed: "Regressed",
  ignored: "Ignored",
};

function Issues({ org, read }: { org: Organization; read: ScopedRead<IssuePage> }) {
  const c = usePalette();
  const web = /^[a-zA-Z0-9_-]+$/.test(org.id)
    ? `${WEB}${formatDestination({ kind: "issues", orgSegment: org.id })}`
    : undefined;
  return (
    <Section title={ISSUES} detail="All environments · Last 24 hours" scope={org.name || org.id}>
      <State read={read} subject={ISSUES.toLowerCase()} />
      {read.data && !read.data.issues.length && !read.data.hasMore && !read.error ? (
        <Row title="No open issues seen in the last 24 hours" />
      ) : null}
      {read.data?.issues.map((issue) => {
        const urgent = issue.status === "new" || issue.status === "regressed";
        const where = [
          issue.platform === "browser" ? "Browser" : "Server",
          issue.service,
          issue.environment,
        ].filter(Boolean);
        return (
          <Row
            key={issue.id}
            icon={{
              name: urgent ? "exclamationmark.circle.fill" : "exclamationmark.circle",
              color: urgent ? c.danger : c.attention,
            }}
            title={issue.title}
            subtitle={[issueStatus[issue.status], ...where, timeAgo(issue.lastSeenAt)].join(" · ")}
            accessibilityLabel={`${issue.title}. ${issueStatus[issue.status]}. ${where.join(", ")}. Last seen ${exactTime(issue.lastSeenAt)}`}
          />
        );
      })}
      {read.data?.hasMore ? <Row title="Only the first 50 are shown" /> : null}
      {web ? <WebRow title={`Open ${ISSUES.toLowerCase()} on the web`} url={web} /> : null}
    </Section>
  );
}

const PREVIEW = 3;

function Promotions({
  org,
  read,
}: {
  org: Organization;
  read: ScopedRead<{ promotions: Promotion[]; truncated: boolean }>;
}) {
  const c = usePalette();
  const [all, setAll] = useState(false);
  const rows = read.data?.promotions ?? [];
  return (
    <Section title={PROMOTIONS} detail="Last 30 days" scope={org.name || org.id}>
      <State read={read} subject={navigation.releases.records ?? ""} />
      {read.data && !rows.length && !read.error ? <Row title="Nothing was promoted" /> : null}
      {rows.slice(0, all ? rows.length : PREVIEW).map((promotion) => {
        const rollback = promotion.kind === "rollback";
        const what = [rollback ? "Rolled back" : "Promoted", promotion.targets.join(", ")]
          .filter(Boolean)
          .join(" · ");
        return (
          <Row
            key={promotion.id}
            icon={{
              name: rollback ? "arrow.uturn.backward" : "arrow.up.circle",
              color: rollback ? c.attention : c.quiet,
            }}
            title={`${promotion.version} · ${promotion.environment}`}
            subtitle={`${what} · ${timeAgo(promotion.promotedAt)}`}
            accessibilityLabel={`${promotion.version} to ${promotion.environment}. ${what}. ${exactTime(promotion.promotedAt)}`}
          />
        );
      })}
      {rows.length > PREVIEW ? (
        <Row
          title={all ? "Show fewer" : `Show all ${rows.length}`}
          onPress={() => setAll((value) => !value)}
        />
      ) : null}
      {read.data?.truncated ? <Row title="Older promotions are not shown" /> : null}
      <WebRow title="Open apps on the web" url={webOrgUrl(org.id, "/projects?show=apps")} />
    </Section>
  );
}

const styles = StyleSheet.create({
  health: {
    flexDirection: "row",
    alignItems: "center",
    gap: 14,
    padding: 16,
    borderRadius: 16,
    borderWidth: 1,
  },
  copy: { flex: 1, gap: 3 },
  stacked: { gap: 20 },
  sideBySide: { flexDirection: "row", alignItems: "flex-start", gap: 20 },
  half: { flex: 1, minWidth: 0 },
  healthTitle: { fontSize: 20, fontWeight: "600" },
  meta: { fontSize: 13, lineHeight: 18 },
  forge: { marginTop: -16, paddingHorizontal: 16, paddingBottom: 8 },
});
