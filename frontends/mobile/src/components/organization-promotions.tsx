import { navigation } from "@reliantlabs/app-core/navigation";
import { useEffect, useState, useSyncExternalStore } from "react";
import { Linking, Pressable, StyleSheet, Text, View } from "react-native";
import { getIdentityEpoch, onSessionTokenChange } from "../lib/auth/session-token";
import { ControlPlaneReadError } from "../lib/control-plane-read";
import type { Organization } from "../lib/organizations";
import { listOrganizationPromotions, type PromotionPage } from "../lib/promotions";
import { usePalette } from "../lib/theme";
import { Action } from "./action";

export function OrganizationPromotions({ org }: { org: Organization }) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const [initialEpoch] = useState(getIdentityEpoch);
  const epoch = useSyncExternalStore(onSessionTokenChange, getIdentityEpoch, getIdentityEpoch);
  if (epoch !== initialEpoch) return null;
  const scope = `Last 30 days · ${org.name || org.id}`;
  const title = `Recent ${navigation.releases.records}`;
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
      {open ? <PromotionList key={org.id} org={org} /> : null}
    </View>
  );
}

function PromotionList({ org }: { org: Organization }) {
  const c = usePalette();
  const [page, setPage] = useState<PromotionPage>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(true);
  const [revision, setRevision] = useState(0);
  const [linkError, setLinkError] = useState(false);
  const { id, name, isDefault } = org;
  const url = /^[a-zA-Z0-9_-]+$/.test(id)
    ? `https://app.reliantlabs.io/o/${encodeURIComponent(id)}/projects?show=apps`
    : undefined;
  useEffect(() => {
    const controller = new AbortController();
    const epoch = getIdentityEpoch();
    void listOrganizationPromotions({ id, name, isDefault }, controller.signal)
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
      {loading ? <Text style={{ color: c.quiet }}>Loading promotions…</Text> : null}
      {error ? (
        <Text accessibilityRole="alert" style={{ color: c.ink }}>
          {error === "denied"
            ? "You don't have access to promotions for this organization."
            : error === "unauthenticated" || error === "session-changed"
              ? "Your session is unavailable."
              : "Promotions unavailable. Check your connection and try again."}
        </Text>
      ) : null}
      {(error || loading) && page ? (
        <Text style={{ color: c.quiet }}>Last known results · May be out of date</Text>
      ) : null}
      {page && page.promotions.length === 0 && !error && !loading ? (
        <Text style={{ color: c.quiet }}>No promotions returned for the last 30 days.</Text>
      ) : null}
      {page?.promotions.map((promotion) => (
        <View key={promotion.id} style={[styles.row, { borderColor: c.border }]}>
          <Text style={[styles.heading, { color: c.ink }]}>{promotion.version}</Text>
          <Text style={{ color: c.quiet }}>
            {promotion.environment} · {promotion.kind === "rollback" ? "Rollback" : "Promote"} ·{" "}
            {promotion.promotedAt}
          </Text>
          <Text style={{ color: c.quiet }}>
            {promotion.targets.length
              ? `Targets: ${promotion.targets.join(", ")}`
              : "Whole release"}
          </Text>
        </View>
      ))}
      {page?.truncated ? (
        <Text style={{ color: c.quiet }}>
          Showing the latest 50 promotions; older results are omitted.
        </Text>
      ) : null}
      <Action
        label={loading ? "Refreshing…" : "Refresh promotions"}
        colors={c}
        disabled={loading}
        onPress={() => {
          setLoading(true);
          setRevision((n) => n + 1);
        }}
      />
      {url ? (
        <>
          <Action
            label="Browse apps on web"
            colors={c}
            onPress={() => {
              setLinkError(false);
              void Linking.openURL(url).catch(() => setLinkError(true));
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
