import { navigation } from "@reliantlabs/app-core/navigation";
import { useEffect, useState } from "react";
import { Linking, Pressable, StyleSheet, Text, View } from "react-native";
import { listAlerts, alertsBrowserUrl, type Alert } from "../lib/alerts";
import { ControlPlaneReadError } from "../lib/control-plane-read";
import type { Organization } from "../lib/organizations";
import { usePalette } from "../lib/theme";
import { Action } from "./action";

export function OrganizationAlerts({ org }: { org: Organization }) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const title = `Organization ${navigation.alerts.label.toLowerCase()}`;
  const scope = `All environments · ${org.name || org.id}`;
  return (
    <View style={styles.section}>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={title}
        accessibilityValue={{ text: scope }}
        accessibilityState={{ expanded: open }}
        style={styles.trigger}
        onPress={() => setOpen(!open)}
      >
        <Text style={[styles.heading, { color: c.ink }]}>
          {title} {open ? "−" : "+"}
        </Text>
        <Text style={{ color: c.quiet }}>{scope}</Text>
      </Pressable>
      {open ? <AlertList key={org.id} org={org} /> : null}
    </View>
  );
}

function AlertList({ org }: { org: Organization }) {
  const c = usePalette();
  const [linkError, setLinkError] = useState(false);
  const [rows, setRows] = useState<Alert[]>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(true);
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    void listAlerts(org.id, controller.signal)
      .then((result) => {
        if (!controller.signal.aborted) {
          setRows(result);
          setError(undefined);
        }
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        const kind = err instanceof ControlPlaneReadError ? err.kind : "unavailable";
        if (kind !== "unavailable") setRows(undefined);
        setError(kind);
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [org.id, revision]);
  const kind = error;
  const url = alertsBrowserUrl(org);
  return (
    <View style={styles.list}>
      {loading ? <Text style={{ color: c.quiet }}>Loading alerts…</Text> : null}
      {error ? (
        <Text accessibilityRole="alert" style={{ color: c.ink }}>
          {kind === "denied"
            ? "You don't have access to alerts for this organization."
            : kind === "unauthenticated" || kind === "session-changed"
              ? "Your session is unavailable."
              : kind === "not-configured"
                ? "Alerting isn't configured for this organization."
                : "Alerts unavailable. Check your connection and try again."}
        </Text>
      ) : null}
      {(error || loading) && rows ? (
        <Text style={{ color: c.quiet }}>Last known results · May be out of date</Text>
      ) : null}
      {rows && rows.length === 0 && !error && !loading ? (
        <Text style={{ color: c.quiet }}>
          No active alerts. No firing or pending alerts returned for this organization.
        </Text>
      ) : null}
      {rows?.map((alert, index) => (
        <View key={`${alert.fingerprint}-${index}`} style={[styles.row, { borderColor: c.border }]}>
          <Text style={[styles.heading, { color: c.ink }]}>{alert.rule}</Text>
          <Text style={{ color: c.quiet }}>
            {alert.state === "firing" ? "Firing" : "Pending"} ·{" "}
            {alert.envId ? `Environment ${alert.envId}` : "Organization"}
          </Text>
        </View>
      ))}
      <Action
        label={loading ? "Refreshing…" : "Refresh alerts"}
        colors={c}
        disabled={loading}
        onPress={() => {
          setLoading(true);
          setRevision((n) => n + 1);
        }}
      />
      {url ? (
        <Action
          label={`Open ${navigation.alerts.label.toLowerCase()} in browser`}
          colors={c}
          onPress={() => {
            setLinkError(false);
            void Linking.openURL(url).catch(() => setLinkError(true));
          }}
        />
      ) : null}
      {url ? (
        <Text style={{ color: c.quiet }}>The browser may ask you to sign in separately.</Text>
      ) : null}
      {linkError ? <Text style={{ color: c.ink }}>Could not open the browser.</Text> : null}
    </View>
  );
}

const styles = StyleSheet.create({
  section: { marginTop: 24, gap: 12 },
  trigger: { minHeight: 44, justifyContent: "center" },
  heading: { fontSize: 16, fontWeight: "600" },
  list: { gap: 10 },
  row: { borderBottomWidth: StyleSheet.hairlineWidth, paddingVertical: 10, gap: 4 },
});
