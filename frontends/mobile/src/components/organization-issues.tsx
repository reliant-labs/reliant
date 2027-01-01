import { navigation } from "@reliantlabs/app-core/navigation";
import { useEffect, useState, useSyncExternalStore } from "react";
import { Linking, Pressable, StyleSheet, Text, View } from "react-native";
import { getIdentityEpoch, onSessionTokenChange } from "../lib/auth/session-token";
import { ControlPlaneReadError } from "../lib/control-plane-read";
import { formatDestination } from "../lib/destinations";
import { listOrganizationIssues, type IssuePage } from "../lib/issues";
import type { Organization } from "../lib/organizations";
import { usePalette } from "../lib/theme";
import { Action } from "./action";

export function OrganizationIssues({ org }: { org: Organization }) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const [initialEpoch] = useState(getIdentityEpoch);
  const epoch = useSyncExternalStore(onSessionTokenChange, getIdentityEpoch, getIdentityEpoch);
  const scope = `All environments · Last 24 hours · ${org.name || org.id}`;
  // A new identity must receive a newly membership-resolved organization from the owner.
  if (epoch !== initialEpoch) return null;
  const title = `Organization ${navigation.issues.records}`;
  return (
    <View style={styles.section}>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={title}
        accessibilityValue={{ text: scope }}
        accessibilityState={{ expanded: open }}
        style={styles.trigger}
        onPress={() => setOpen((value) => !value)}
      >
        <Text style={[styles.heading, { color: c.ink }]}>
          {title} {open ? "−" : "+"}
        </Text>
        <Text style={{ color: c.quiet }}>{scope}</Text>
      </Pressable>
      {open ? <IssueList key={org.id} org={org} /> : null}
    </View>
  );
}

function IssueList({ org }: { org: Organization }) {
  const c = usePalette();
  const [page, setPage] = useState<IssuePage>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(true);
  const [revision, setRevision] = useState(0);
  const [linkError, setLinkError] = useState(false);
  const { id, name, isDefault } = org;
  const errorsUrl = /^[a-zA-Z0-9_-]{1,192}$/.test(id)
    ? `https://app.reliantlabs.io${formatDestination({ kind: "issues", orgSegment: id })}`
    : undefined;
  useEffect(() => {
    const controller = new AbortController();
    const epoch = getIdentityEpoch();
    void listOrganizationIssues({ id, name, isDefault }, controller.signal)
      .then((result) => {
        if (!controller.signal.aborted && getIdentityEpoch() === epoch) {
          setPage(result);
          setError(undefined);
        }
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted || getIdentityEpoch() !== epoch) return;
        const kind = err instanceof ControlPlaneReadError ? err.kind : "unavailable";
        if (kind !== "unavailable") setPage(undefined);
        setError(kind);
      })
      .finally(() => {
        if (!controller.signal.aborted && getIdentityEpoch() === epoch) setLoading(false);
      });
    return () => controller.abort();
  }, [id, name, isDefault, revision]);
  return (
    <View style={styles.list}>
      {loading ? <Text style={{ color: c.quiet }}>Loading issues…</Text> : null}
      {error ? (
        <Text accessibilityRole="alert" style={{ color: c.ink }}>
          {error === "denied"
            ? "You don't have access to issues for this organization."
            : error === "unauthenticated" || error === "session-changed"
              ? "Your session is unavailable."
              : error === "not-configured"
                ? "Issues aren't configured for this organization."
                : error === "not-set-up"
                  ? "No issues yet. They show up here once you deploy an app with Reliant."
                  : "Issues unavailable. Check your connection and try again."}
        </Text>
      ) : null}
      {(error || loading) && page ? (
        <Text style={{ color: c.quiet }}>Last known results · May be out of date</Text>
      ) : null}
      {page && page.issues.length === 0 && !page.hasMore && !error && !loading ? (
        <Text style={{ color: c.quiet }}>No open issues seen in the last 24 hours.</Text>
      ) : null}
      {page?.issues.map((issue) => (
        <View key={issue.id} style={[styles.row, { borderColor: c.border }]}>
          <Text style={[styles.heading, { color: c.ink }]}>{issue.title}</Text>
          <Text style={{ color: c.quiet }}>
            {[issue.status, issue.platform, issue.service, issue.environment]
              .filter(Boolean)
              .join(" · ")}
          </Text>
          <Text style={{ color: c.quiet }}>Last seen {issue.lastSeenAt}</Text>
        </View>
      ))}
      {page?.hasMore ? (
        <Text style={{ color: c.quiet }}>Showing first page · More in Forge</Text>
      ) : null}
      <Action
        label={loading ? "Refreshing…" : "Refresh issues"}
        colors={c}
        disabled={loading}
        onPress={() => {
          setLoading(true);
          setRevision((n) => n + 1);
        }}
      />
      {errorsUrl ? (
        <>
          <Action
            label={`Open ${navigation.issues.label} in browser`}
            colors={c}
            onPress={() => {
              setLinkError(false);
              void Linking.openURL(errorsUrl).catch(() => setLinkError(true));
            }}
          />
          <Text style={{ color: c.quiet }}>The browser may ask you to sign in separately.</Text>
        </>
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
