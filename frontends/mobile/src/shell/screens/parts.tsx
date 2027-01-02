import type { SFSymbol } from "expo-symbols";
import { useRef, useState, type ComponentRef, type ReactNode } from "react";
import {
  ActionSheetIOS,
  findNodeHandle,
  Linking,
  Platform,
  Pressable,
  RefreshControl,
  ScrollView,
  StyleSheet,
  Text,
  useColorScheme,
  View,
} from "react-native";
import { useSafeAreaInsets } from "react-native-safe-area-context";
import { Action } from "../../components/action";
import { NativeIcon } from "../../components/native-icon";
import { usePalette } from "../../lib/theme";
import { useShell, type ShellSession } from "../context";

/** The scrolling body of a tab: clear of the header, tab bar and side rail. */
export function Screen({
  children,
  refreshing = false,
  onRefresh,
  wide = false,
}: {
  children: ReactNode;
  /** The tab lays its own columns out, so it takes more than a reading width. */
  wide?: boolean;
  refreshing?: boolean;
  onRefresh?: () => void;
}) {
  const c = usePalette();
  const shell = useShell();
  const { left, right, bottom } = useSafeAreaInsets();
  const android = Platform.OS === "android";
  return (
    <ScrollView
      contentInsetAdjustmentBehavior="automatic"
      refreshControl={
        onRefresh ? (
          <RefreshControl refreshing={refreshing} onRefresh={onRefresh} tintColor={c.quiet} />
        ) : undefined
      }
      contentContainerStyle={[
        styles.content,
        {
          // Android's tab container already applies its insets.
          paddingLeft: 16 + (android ? 0 : left),
          paddingRight: 16 + (android ? 0 : right + (shell?.trailingInset ?? 0)),
          paddingBottom: 24 + (android || Platform.OS === "ios" ? 0 : bottom),
        },
      ]}
    >
      <View style={[styles.column, wide && styles.wideColumn]}>{children}</View>
    </ScrollView>
  );
}

export function Section({
  title,
  detail,
  scope,
  children,
}: {
  title?: string;
  detail?: string;
  /** Read out with the heading, not shown: the organization the section covers. */
  scope?: string;
  children: ReactNode;
}) {
  const c = usePalette();
  return (
    <View style={styles.section}>
      {title ? (
        <View
          accessible
          accessibilityRole="header"
          accessibilityLabel={[title, detail, scope].filter(Boolean).join(", ")}
          style={styles.sectionHeader}
        >
          <Text style={[styles.sectionTitle, { color: c.ink }]}>{title}</Text>
          {detail ? <Text style={[styles.meta, { color: c.quiet }]}>{detail}</Text> : null}
        </View>
      ) : null}
      <View style={[styles.card, { backgroundColor: c.rail, borderColor: c.border }]}>
        {children}
      </View>
    </View>
  );
}

export function Row({
  title,
  subtitle,
  icon,
  accessibilityLabel,
  external,
  onPress,
}: {
  title: string;
  subtitle?: string;
  icon?: { name: SFSymbol; color: string };
  accessibilityLabel?: string;
  external?: boolean;
  onPress?: () => void;
}) {
  const c = usePalette();
  const body = (
    <>
      {icon ? <NativeIcon name={icon.name} size={18} color={icon.color} /> : null}
      <View style={styles.copy}>
        <Text style={[styles.rowTitle, { color: onPress ? c.action : c.ink }]}>{title}</Text>
        {subtitle ? <Text style={[styles.meta, { color: c.quiet }]}>{subtitle}</Text> : null}
      </View>
      {external ? <NativeIcon name="arrow.up.right" size={14} color={c.action} /> : null}
    </>
  );
  // A disabled button is announced as dimmed, so a record is not a button.
  if (!onPress)
    return (
      <View accessible accessibilityLabel={accessibilityLabel} style={styles.row}>
        {body}
      </View>
    );
  return (
    <Pressable
      accessibilityRole={external ? "link" : "button"}
      accessibilityLabel={accessibilityLabel}
      onPress={onPress}
      android_ripple={{ color: c.selected }}
      style={({ pressed }) => [styles.row, pressed && { backgroundColor: c.surface }]}
    >
      {body}
    </Pressable>
  );
}

export function Note({ children }: { children: ReactNode }) {
  const c = usePalette();
  return <Text style={[styles.note, { color: c.quiet }]}>{children}</Text>;
}

/** A link that leaves the app; says so when the browser cannot be opened. */
export function WebRow({
  title,
  subtitle,
  url,
}: {
  title: string;
  subtitle?: string;
  url: string;
}) {
  const [failed, setFailed] = useState(false);
  return (
    <Row
      external
      title={title}
      subtitle={failed ? "Couldn’t open it. Try again." : subtitle}
      onPress={() => {
        setFailed(false);
        void Linking.openURL(url).catch(() => setFailed(true));
      }}
    />
  );
}

/**
 * One choice as a compact control: a native action sheet on iOS, an inline list
 * on Android. With nothing to choose between it is only the name.
 */
export function ChoiceControl({
  name,
  label,
  hint,
  icon,
  options,
  selected,
  onSelect,
}: {
  /** What is being chosen, e.g. "Organization". */
  name: string;
  label: string;
  hint: string;
  icon: SFSymbol;
  options: readonly { id: string; label: string }[];
  selected?: string;
  /** Gets an id from the list that was on screen; it may be gone by now. */
  onSelect: (id: string) => void;
}) {
  const c = usePalette();
  const scheme = useColorScheme();
  const [open, setOpen] = useState(false);
  const anchor = useRef<ComponentRef<typeof View>>(null);
  if (options.length === 1)
    return (
      <Text accessibilityLabel={`${name}: ${label}`} style={[styles.single, { color: c.quiet }]}>
        {label}
      </Text>
    );
  const pick = () => {
    if (Platform.OS !== "ios") {
      setOpen((value) => !value);
      return;
    }
    ActionSheetIOS.showActionSheetWithOptions(
      {
        title: name,
        options: [
          ...options.map((option) => `${option.label}${option.id === selected ? "  ✓" : ""}`),
          "Cancel",
        ],
        cancelButtonIndex: options.length,
        anchor: findNodeHandle(anchor.current) ?? undefined,
        userInterfaceStyle: scheme === "dark" ? "dark" : "light",
      },
      (index) => {
        const picked = options[index];
        if (picked) onSelect(picked.id);
      },
    );
  };
  return (
    <View style={[styles.choice, open && styles.choiceOpen]}>
      <Pressable
        ref={anchor}
        accessibilityRole="button"
        accessibilityLabel={`${name}: ${label}`}
        accessibilityHint={hint}
        accessibilityState={Platform.OS === "ios" ? undefined : { expanded: open }}
        onPress={pick}
        style={({ pressed }) => [
          styles.choiceButton,
          { backgroundColor: c.surface, opacity: pressed ? 0.7 : 1 },
        ]}
      >
        <NativeIcon name={icon} size={16} color={c.action} />
        <Text numberOfLines={2} style={[styles.choiceName, { color: c.action }]}>
          {label}
        </Text>
        <NativeIcon name="chevron.up.chevron.down" size={12} color={c.action} />
      </Pressable>
      {open ? (
        <View style={[styles.card, { backgroundColor: c.rail, borderColor: c.border }]}>
          {options.map((option) => (
            <Row
              key={option.id}
              title={option.label}
              icon={option.id === selected ? { name: "checkmark", color: c.action } : undefined}
              onPress={() => {
                setOpen(false);
                onSelect(option.id);
              }}
            />
          ))}
        </View>
      ) : null}
    </View>
  );
}

/** The one organization selection, shared by every tab. */
export function OrganizationControl({ session }: { session: ShellSession }) {
  const { organizations, orgId, selectOrg } = session;
  if (organizations.length === 0) return null;
  const current = organizations.find((org) => org.id === orgId);
  return (
    <ChoiceControl
      name="Organization"
      label={current?.name || current?.id || "Choose an organization"}
      hint="Changes which organization every tab shows"
      icon="building.2"
      options={organizations.map((org) => ({ id: org.id, label: org.name || org.id }))}
      selected={orgId}
      // selectOrg re-checks membership.
      onSelect={selectOrg}
    />
  );
}

/**
 * What a tab can say before it has an organization to read. Returns the ready
 * session to `children`, which is never called for a scope that is not settled.
 */
export function WithSession({ children }: { children: (session: ShellSession) => ReactNode }) {
  const c = usePalette();
  const session = useShell()?.session;
  if (!session || session.status === "loading") return <Note>Loading organizations…</Note>;
  if (session.status === "unavailable")
    return (
      <View style={styles.section}>
        <Note>Organizations unavailable.</Note>
        <Action colors={c} label="Retry" onPress={session.retry} />
      </View>
    );
  if (session.status === "choose")
    return (
      <>
        <Note>Choose an organization to continue.</Note>
        <Section>
          {session.organizations.map((org) => (
            <Row
              key={org.id}
              title={org.name || org.id}
              onPress={() => session.selectOrg(org.id)}
            />
          ))}
        </Section>
      </>
    );
  return <>{children(session)}</>;
}

const styles = StyleSheet.create({
  // Aligned with the large title, not centered under it on a wide screen.
  content: { paddingTop: 8, alignItems: "flex-start" },
  column: { width: "100%", maxWidth: 640, gap: 20 },
  wideColumn: { maxWidth: 1120 },
  section: { gap: 7 },
  sectionHeader: { paddingHorizontal: 16, gap: 1 },
  sectionTitle: { fontSize: 17, fontWeight: "600" },
  choice: { gap: 7, maxWidth: "100%", alignItems: "flex-start" },
  choiceOpen: { width: "100%", alignItems: "stretch" },
  choiceButton: {
    alignSelf: "flex-start",
    maxWidth: "100%",
    minHeight: 44,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    paddingHorizontal: 14,
    paddingVertical: 6,
    borderRadius: 22,
  },
  choiceName: { flexShrink: 1, fontSize: 16, fontWeight: "600" },
  single: { fontSize: 15, paddingHorizontal: 16 },
  card: { borderRadius: 16, borderWidth: StyleSheet.hairlineWidth, overflow: "hidden" },
  row: {
    minHeight: 52,
    flexDirection: "row",
    alignItems: "center",
    gap: 12,
    paddingHorizontal: 16,
    paddingVertical: 10,
  },
  copy: { flex: 1, gap: 2 },
  rowTitle: { fontSize: 17 },
  meta: { fontSize: 13 },
  note: { fontSize: 15, lineHeight: 21, paddingHorizontal: 4 },
});
