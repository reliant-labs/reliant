import { navigation } from "@reliantlabs/app-core/navigation";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { getIdentityEpoch, onSessionTokenChange } from "../lib/auth/session-token";
import { ControlPlaneReadError, controlPlaneRead } from "../lib/control-plane-read";
import { decodeForgeVulnerabilitySummary } from "../lib/forge-vulnerability-summary";
import { decodeForgeRecentTestRuns } from "../lib/forge-recent-test-runs";
import { createEnvironmentVerifier, ForgeEnvironmentPanel } from "./forge-environment-panel";
import { ForgeVulnerabilitySummaryPanel } from "./forge-vulnerability-summary";
import { ForgeRecentTestRunsPanel } from "./forge-recent-test-runs";
import {
  listForgeApps,
  listForgeEnvironments,
  type ForgeApps,
  type ForgeEnvironment,
} from "../lib/forge-roster";
import { listMyOrganizations, type Organization } from "../lib/organizations";
import { usePalette } from "../lib/theme";
import { Action } from "./action";
import { NativeIcon } from "./native-icon";

// This is a verified selection, not a credential or authorization grant. Consumers must
// still authorize their own reads. It exists only while this selector is mounted.
export type ForgeSelection = { orgId: string; app: string; environment: ForgeEnvironment };

export function ForgeSelector({
  org,
  heading,
}: {
  org: Organization;
  /** Plainer words, and a chevron, where the panel is not a Settings list item. */
  heading?: { title: string; detail: string };
}) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const retire = useRef<() => void>(() => {});
  const [initialEpoch] = useState(getIdentityEpoch);
  const epoch = useSyncExternalStore(onSessionTokenChange, getIdentityEpoch, getIdentityEpoch);
  if (epoch !== initialEpoch) return null;
  const scope = `${org.name || org.id} · Not saved`;
  return (
    <View style={styles.section}>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={heading?.title ?? "Forge app and environment"}
        accessibilityValue={{ text: scope }}
        accessibilityState={{ expanded: open }}
        style={[styles.trigger, heading && styles.disclosure]}
        onPress={() => {
          if (open) retire.current();
          setOpen((value) => !value);
        }}
      >
        <View style={styles.headingCopy}>
          <Text style={[styles.heading, { color: c.ink }]}>
            {heading?.title ?? `Forge app and environment ${open ? "−" : "+"}`}
          </Text>
          <Text style={{ color: c.quiet }}>{heading?.detail ?? scope}</Text>
        </View>
        {heading ? (
          <NativeIcon name={open ? "chevron.down" : "chevron.right"} size={14} color={c.quiet} />
        ) : null}
      </Pressable>
      {open ? <Selector key={org.id} orgId={org.id} retireRef={retire} /> : null}
    </View>
  );
}

function message(error: unknown): string {
  const kind = error instanceof ControlPlaneReadError ? error.kind : "unavailable";
  if (kind === "denied")
    return "You don't have access to Forge apps or environments for this organization.";
  if (kind === "unauthenticated" || kind === "session-changed")
    return "Your session is unavailable.";
  return "Forge apps or environments are unavailable. Try again.";
}

function Selector({ orgId, retireRef }: { orgId: string; retireRef: React.RefObject<() => void> }) {
  const c = usePalette();
  const [roster, setRoster] = useState<ForgeApps>();
  const [app, setApp] = useState<string>();
  const [environments, setEnvironments] = useState<ForgeEnvironment[]>();
  const [selection, setSelection] = useState<ForgeSelection>();
  const [verifier, setVerifier] = useState<ReturnType<typeof createEnvironmentVerifier>>();
  const [selectionRevision, setSelectionRevision] = useState(0);
  const verifierRef = useRef<ReturnType<typeof createEnvironmentVerifier>>(undefined);
  const retireSelection = () => {
    verifierRef.current?.stop();
    verifierRef.current = undefined;
    setVerifier(undefined);
    setSelection(undefined);
  };
  useEffect(() => {
    retireRef.current = () => {
      verifierRef.current?.stop();
    };
    return () => {
      retireRef.current = () => {};
    };
  }, [retireRef]);
  useEffect(
    () => () => {
      verifierRef.current?.stop();
    },
    [],
  );
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(true);
  const [revision, setRevision] = useState(0);
  // Invalidate pending environment results synchronously, before React effect cleanup.
  const environmentIntent = useRef(0);
  useEffect(() => {
    const controller = new AbortController();
    const epoch = getIdentityEpoch();
    void (async () => {
      try {
        const memberships = await listMyOrganizations(controller.signal);
        if (controller.signal.aborted || getIdentityEpoch() !== epoch) return;
        const result = await listForgeApps(memberships, orgId, controller.signal);
        if (!controller.signal.aborted && getIdentityEpoch() === epoch) setRoster(result);
      } catch (err) {
        if (!controller.signal.aborted && getIdentityEpoch() === epoch) setError(message(err));
      } finally {
        if (!controller.signal.aborted && getIdentityEpoch() === epoch) setLoading(false);
      }
    })();
    return () => controller.abort();
  }, [orgId, revision]);
  useEffect(() => {
    if (!roster || !app) return;
    const controller = new AbortController();
    const epoch = getIdentityEpoch();
    const intent = environmentIntent.current;
    const isCurrent = () =>
      !controller.signal.aborted &&
      getIdentityEpoch() === epoch &&
      environmentIntent.current === intent;
    void listForgeEnvironments(roster, app, controller.signal)
      .then((result) => {
        if (isCurrent()) setEnvironments(result);
      })
      .catch((err: unknown) => {
        if (isCurrent()) setError(message(err));
      })
      .finally(() => {
        if (isCurrent()) setLoading(false);
      });
    return () => controller.abort();
  }, [roster, app]);
  const refresh = () => {
    environmentIntent.current += 1;
    setRoster(undefined);
    setApp(undefined);
    setEnvironments(undefined);
    retireSelection();
    setError(undefined);
    setLoading(true);
    setRevision((value) => value + 1);
  };
  return (
    <View style={styles.list}>
      <Text style={{ color: c.quiet }}>
        Choose an app and a live environment. Selection is temporary.
      </Text>
      {loading ? (
        <Text style={{ color: c.quiet }}>Loading Forge {app ? "environments" : "apps"}…</Text>
      ) : null}
      {error ? (
        <Text accessibilityRole="alert" style={{ color: c.ink }}>
          {error}
        </Text>
      ) : null}
      {roster && roster.apps.length === 0 && !loading && !error ? (
        <Text style={{ color: c.quiet }}>No registered Forge apps returned.</Text>
      ) : null}
      {roster?.apps.map((name) => (
        <Pressable
          key={name}
          accessibilityRole="button"
          accessibilityLabel={`App ${name}`}
          accessibilityState={{ selected: app === name }}
          style={[styles.row, { borderColor: c.border }]}
          onPress={() => {
            environmentIntent.current += 1;
            retireSelection();
            setEnvironments(undefined);
            setError(undefined);
            setLoading(true);
            setApp(name);
            if (name === app) {
              setApp(undefined);
              setLoading(false);
            }
          }}
        >
          <Text style={{ color: c.ink }}>
            {app === name ? "✓ " : ""}
            {name}
          </Text>
        </Pressable>
      ))}
      {app && environments?.length === 0 && !loading && !error ? (
        <Text style={{ color: c.quiet }}>No live environments returned for this app.</Text>
      ) : null}
      {app &&
        environments?.map((env) => (
          <Pressable
            key={env.id}
            accessibilityRole="button"
            accessibilityLabel={`Environment ${env.name}`}
            accessibilityState={{ selected: selection?.environment.id === env.id }}
            style={[styles.row, { borderColor: c.border }]}
            onPress={() => {
              retireSelection();
              const scope = { orgId, project: app, environmentId: env.id };
              const next = createEnvironmentVerifier(scope, () => {
                if (verifierRef.current === next) {
                  retireSelection();
                  environmentIntent.current += 1;
                  setRoster(undefined);
                  setApp(undefined);
                  setEnvironments(undefined);
                  setLoading(false);
                  setError(
                    "This selection is no longer available. Refresh Forge apps to choose again.",
                  );
                }
              });
              verifierRef.current = next;
              setVerifier(next);
              setSelectionRevision((value) => value + 1);
              setSelection({ orgId, app, environment: env });
            }}
          >
            <Text style={{ color: c.ink }}>
              {selection?.environment.id === env.id ? "✓ " : ""}
              {env.name}
            </Text>
          </Pressable>
        ))}
      {selection && verifier ? (
        <EnvironmentPanels key={selectionRevision} selection={selection} verifier={verifier} />
      ) : null}
      <Action
        label={loading ? "Refreshing…" : "Refresh Forge apps"}
        colors={c}
        disabled={loading}
        onPress={refresh}
      />
    </View>
  );
}

function EnvironmentPanels({
  selection,
  verifier,
}: {
  selection: ForgeSelection;
  verifier: ReturnType<typeof createEnvironmentVerifier>;
}) {
  const scope = {
    orgId: selection.orgId,
    project: selection.app,
    environmentId: selection.environment.id,
  };
  return (
    <View key={`${selection.orgId}:${selection.app}:${selection.environment.id}`}>
      <ForgeEnvironmentPanel
        label={navigation.vulnerabilities.label}
        signal={verifier.signal}
        verify={verifier.verify}
        read={(signal) => controlPlaneRead({ vulnerabilitySummary: scope }, signal)}
        decode={(body) => decodeForgeVulnerabilitySummary(body, scope.environmentId)}
        render={(summary) => <ForgeVulnerabilitySummaryPanel summary={summary} />}
      />
      <ForgeEnvironmentPanel
        label={`Recent Test ${navigation["test-runs"].label}`}
        signal={verifier.signal}
        verify={verifier.verify}
        read={(signal) => controlPlaneRead({ recentTestRuns: scope }, signal)}
        decode={(body) => decodeForgeRecentTestRuns(body, scope)}
        render={(runs) => <ForgeRecentTestRunsPanel runs={runs} />}
      />
    </View>
  );
}

const styles = StyleSheet.create({
  section: { marginTop: 24, gap: 12 },
  trigger: { minHeight: 44, justifyContent: "center" },
  disclosure: { flexDirection: "row", alignItems: "center", gap: 12, paddingVertical: 8 },
  headingCopy: { flexShrink: 1, flexGrow: 1 },
  heading: { fontSize: 16, fontWeight: "600" },
  list: { gap: 10 },
  row: { minHeight: 44, justifyContent: "center", borderBottomWidth: StyleSheet.hairlineWidth },
});
