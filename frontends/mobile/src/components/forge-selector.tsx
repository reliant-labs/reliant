import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { Pressable, StyleSheet, Text, View } from "react-native";
import { getIdentityEpoch, onSessionTokenChange } from "../lib/auth/session-token";
import { ControlPlaneReadError } from "../lib/control-plane-read";
import {
  listForgeApps,
  listForgeEnvironments,
  type ForgeApps,
  type ForgeEnvironment,
} from "../lib/forge-roster";
import { listMyOrganizations, type Organization } from "../lib/organizations";
import { usePalette } from "../lib/theme";
import { Action } from "./action";

// This is a verified selection, not a credential or authorization grant. Consumers must
// still authorize their own reads. It exists only while this selector is mounted.
export type ForgeSelection = { orgId: string; app: string; environment: ForgeEnvironment };

export function ForgeSelector({ org }: { org: Organization }) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const [initialEpoch] = useState(getIdentityEpoch);
  const epoch = useSyncExternalStore(onSessionTokenChange, getIdentityEpoch, getIdentityEpoch);
  if (epoch !== initialEpoch) return null;
  return (
    <View style={styles.section}>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Forge app and environment"
        accessibilityState={{ expanded: open }}
        style={styles.trigger}
        onPress={() => setOpen((value) => !value)}
      >
        <Text style={[styles.heading, { color: c.ink }]}>
          Forge app and environment {open ? "−" : "+"}
        </Text>
        <Text style={{ color: c.quiet }}>{org.name || org.id} · Not saved</Text>
      </Pressable>
      {open ? <Selector key={org.id} orgId={org.id} /> : null}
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

function Selector({ orgId }: { orgId: string }) {
  const c = usePalette();
  const [roster, setRoster] = useState<ForgeApps>();
  const [app, setApp] = useState<string>();
  const [environments, setEnvironments] = useState<ForgeEnvironment[]>();
  const [selection, setSelection] = useState<ForgeSelection>();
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
    setSelection(undefined);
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
            setSelection(undefined);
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
            onPress={() => setSelection({ orgId, app, environment: env })}
          >
            <Text style={{ color: c.ink }}>
              {selection?.environment.id === env.id ? "✓ " : ""}
              {env.name}
            </Text>
          </Pressable>
        ))}
      <Action
        label={loading ? "Refreshing…" : "Refresh Forge apps"}
        colors={c}
        disabled={loading}
        onPress={refresh}
      />
    </View>
  );
}

const styles = StyleSheet.create({
  section: { marginTop: 24, gap: 12 },
  trigger: { minHeight: 44, justifyContent: "center" },
  heading: { fontSize: 16, fontWeight: "600" },
  list: { gap: 10 },
  row: { minHeight: 44, justifyContent: "center", borderBottomWidth: StyleSheet.hairlineWidth },
});
