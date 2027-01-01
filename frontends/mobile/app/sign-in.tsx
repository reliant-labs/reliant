import { useRef, useState, type ComponentRef, type ReactNode } from "react";
import * as WebBrowser from "expo-web-browser";
import {
  ActivityIndicator,
  Image,
  Keyboard,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
  useWindowDimensions,
} from "react-native";
import { useSafeAreaInsets } from "react-native-safe-area-context";

import { NativeIcon } from "../src/components/native-icon";
import { HandoffError } from "../src/lib/auth/handoff";
import { PERSON_MODE, type PersonSignInMethod } from "../src/lib/auth/person";
import { SETUP_URL } from "../src/lib/auth/readiness";
import { useAuth } from "../src/lib/auth/use-auth";
import { usePalette } from "../src/lib/theme";

const HERO = "#101A30";
const HERO_COPY = "#BAC8E0";
// Provider buttons are white with black type in both appearances: Apple allows
// its button only in black or white, and one fill keeps the three a set.
const PROVIDER_FILL = "#FFFFFF";
const PROVIDER_INK = "#000000";
const PROVIDER_BORDER = "#C9CAD2";

function messageFor(err: unknown): string | null {
  if (err instanceof HandoffError) return err.code === "cancelled" ? null : err.message;
  return "Sign-in failed. Try again.";
}

function SignInFrame({
  title,
  subtitle,
  children,
}: {
  title?: string;
  subtitle?: string;
  children: ReactNode;
}) {
  const palette = usePalette();
  const { top, bottom, left, right } = useSafeAreaInsets();
  const { width, height, fontScale } = useWindowDimensions();
  const compact = height < 760 || (height < 900 && fontScale > 1.15);
  // Keep the column centered on the display, not between asymmetric insets
  // such as the Duo's trailing status bar. Still clear the larger inset.
  const gutter = Math.max(left, right) + 24;
  const wide = width - 2 * gutter >= 560;
  return (
    <KeyboardAvoidingView
      style={{ flex: 1, backgroundColor: HERO }}
      behavior={Platform.OS === "ios" ? "padding" : undefined}
    >
      <ScrollView
        keyboardShouldPersistTaps="handled"
        keyboardDismissMode={Platform.OS === "ios" ? "interactive" : "on-drag"}
        automaticallyAdjustContentInsets={false}
        contentInsetAdjustmentBehavior="never"
        contentContainerStyle={styles.scroll}
      >
        <View
          style={[
            styles.hero,
            !title && styles.brandOnlyHero,
            {
              paddingTop: top + (compact ? 16 : 26),
              paddingHorizontal: gutter,
            },
          ]}
        >
          <View
            pointerEvents="none"
            accessibilityElementsHidden
            importantForAccessibility="no-hide-descendants"
            style={styles.heroArt}
          >
            <View style={styles.orbitOuter} />
            <View style={styles.orbitInner} />
            <View style={styles.orbitPoint} />
          </View>
          <View
            style={[styles.column, { gap: compact ? 18 : 26, paddingBottom: compact ? 29 : 39 }]}
          >
            <View
              accessible
              accessibilityRole={title ? undefined : "header"}
              accessibilityLabel="Reliant"
              style={[styles.brand, wide && !title && styles.centerBrand]}
            >
              <Image
                source={require("../assets/icons/reliant-mark.png")}
                resizeMode="contain"
                style={title ? { width: 33, height: 25 } : { width: 55, height: 37 }}
                accessible={false}
              />
              <Text style={[styles.wordmark, !title && styles.largeWordmark]}>Reliant</Text>
            </View>
            {title ? (
              <View style={styles.heroText}>
                <Text
                  accessibilityRole="header"
                  style={[styles.title, compact && styles.compactTitle]}
                >
                  {title}
                </Text>
                {subtitle ? <Text style={styles.subtitle}>{subtitle}</Text> : null}
              </View>
            ) : null}
          </View>
        </View>
        <View
          style={[
            styles.panel,
            {
              backgroundColor: palette.background,
              paddingHorizontal: gutter,
              paddingBottom: bottom + 16,
            },
          ]}
        >
          <View style={styles.column}>{children}</View>
        </View>
      </ScrollView>
    </KeyboardAvoidingView>
  );
}

function SignInButton({
  label,
  onPress,
  disabled = false,
  loading = false,
  tone = "primary",
  icon,
  showArrow = true,
}: {
  label: string;
  onPress: () => void;
  disabled?: boolean;
  loading?: boolean;
  tone?: "primary" | "provider" | "outline" | "text";
  icon?: ReactNode;
  showArrow?: boolean;
}) {
  const c = usePalette();
  const { fontScale } = useWindowDimensions();
  const provider = tone === "provider";
  const fg = provider
    ? PROVIDER_INK
    : tone === "primary"
      ? c.onAction
      : tone === "text"
        ? c.action
        : c.ink;
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityState={{ disabled, busy: loading }}
      disabled={disabled}
      onPress={onPress}
      style={({ pressed }) => [
        styles.button,
        {
          backgroundColor: provider
            ? PROVIDER_FILL
            : tone === "primary"
              ? c.action
              : tone === "outline"
                ? c.rail
                : "transparent",
          borderColor: provider ? PROVIDER_BORDER : tone === "outline" ? c.border : "transparent",
        },
        { opacity: disabled && !loading ? 0.53 : pressed ? 0.76 : 1 },
      ]}
    >
      {/* One width for every provider, growing with the text size, so the logos line up. */}
      <View
        style={[
          styles.buttonContent,
          provider && { width: 29 + 153 * fontScale, maxWidth: "100%" },
        ]}
      >
        {loading ? (
          <ActivityIndicator color={fg} style={provider && styles.providerIcon} />
        ) : icon ? (
          <View
            accessible={false}
            accessibilityElementsHidden
            importantForAccessibility="no-hide-descendants"
          >
            {icon}
          </View>
        ) : null}
        <Text style={[styles.buttonText, { color: fg }]}>{label}</Text>
      </View>
      {showArrow && !loading && !icon && tone === "primary" ? (
        <NativeIcon name="arrow.right" color={fg} size={17} />
      ) : null}
    </Pressable>
  );
}

export default function SignIn() {
  const { signIn, readiness, refresh, logout } = useAuth();
  const c = usePalette();
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [revealed, setRevealed] = useState(false);
  const [field, setField] = useState<"email" | "password" | null>(null);
  const passwordInput = useRef<ComponentRef<typeof TextInput>>(null);
  const requestActive = useRef(false);
  const submitting = busy !== null;
  const canSubmit = !submitting && !!email.trim() && !!password;

  async function perform(key: string, request: () => Promise<void>, after?: () => void) {
    if (requestActive.current) return;
    requestActive.current = true;
    setBusy(key);
    setError(null);
    try {
      await request();
    } catch (err) {
      setError(messageFor(err));
    } finally {
      after?.();
      requestActive.current = false;
      setBusy(null);
    }
  }

  const authenticate = (method?: PersonSignInMethod) => {
    Keyboard.dismiss();
    return perform(
      method?.kind === "oauth" ? method.provider : (method?.kind ?? "browser"),
      () => signIn(method),
      () => {
        if (method?.kind === "password") {
          setPassword("");
          setRevealed(false);
        }
      },
    );
  };
  const submitPassword = () =>
    canSubmit ? authenticate({ kind: "password", email: email.trim(), password }) : undefined;
  const errorNote = error ? (
    <View style={[styles.notice, { backgroundColor: c.rail, borderColor: c.border }]}>
      <NativeIcon name="exclamationmark.circle" color={c.danger} size={17} />
      <Text
        accessibilityRole="alert"
        accessibilityLiveRegion="polite"
        style={[styles.error, { color: c.danger }]}
      >
        {error}
      </Text>
    </View>
  ) : null;

  if (readiness === "incomplete" || readiness === "unavailable") {
    const incomplete = readiness === "incomplete";
    return (
      <SignInFrame
        title={incomplete ? "Finish setup" : "Setup unavailable"}
        subtitle={
          incomplete
            ? "Finish setting up your account on the web, then come back to Reliant."
            : "We’re having trouble restoring your session. Reliant will retry automatically, or you can retry now."
        }
      >
        <View style={styles.actions}>
          {incomplete ? (
            <SignInButton
              label="Finish setup on web"
              disabled={submitting}
              loading={busy === "setup"}
              onPress={() =>
                perform("setup", async () => {
                  await WebBrowser.openBrowserAsync(SETUP_URL);
                  await refresh();
                })
              }
            />
          ) : null}
          <SignInButton
            label="Retry"
            tone={incomplete ? "outline" : "primary"}
            disabled={submitting}
            loading={busy === "retry"}
            onPress={() => perform("retry", refresh)}
          />
          <SignInButton
            label="Sign out"
            tone="text"
            disabled={submitting}
            loading={busy === "logout"}
            onPress={() => perform("logout", logout)}
          />
          {errorNote}
        </View>
      </SignInFrame>
    );
  }

  return (
    <SignInFrame>
      {PERSON_MODE ? (
        <>
          <View style={styles.form}>
            <View
              style={[
                styles.inputShell,
                { backgroundColor: c.rail, borderColor: field === "email" ? c.action : c.border },
              ]}
            >
              <TextInput
                accessibilityLabel="Email"
                autoCapitalize="none"
                autoCorrect={false}
                autoComplete="email"
                keyboardType="email-address"
                returnKeyType="next"
                submitBehavior="submit"
                onSubmitEditing={() => passwordInput.current?.focus()}
                placeholder="you@example.com"
                placeholderTextColor={c.quiet}
                editable={!submitting}
                value={email}
                onFocus={() => setField("email")}
                onBlur={() => setField(null)}
                onChangeText={setEmail}
                style={[styles.input, { color: c.ink }]}
                selectionColor={c.action}
              />
            </View>
            <View
              style={[
                styles.inputShell,
                {
                  backgroundColor: c.rail,
                  borderColor: field === "password" ? c.action : c.border,
                },
              ]}
            >
              <TextInput
                ref={passwordInput}
                accessibilityLabel="Password"
                autoCapitalize="none"
                autoCorrect={false}
                autoComplete="current-password"
                secureTextEntry={!revealed}
                returnKeyType="go"
                onSubmitEditing={submitPassword}
                placeholder="Enter your password"
                placeholderTextColor={c.quiet}
                editable={!submitting}
                value={password}
                onFocus={() => setField("password")}
                onBlur={() => setField(null)}
                onChangeText={setPassword}
                style={[styles.input, { color: c.ink }]}
                selectionColor={c.action}
              />
              <Pressable
                accessibilityRole="button"
                accessibilityLabel={revealed ? "Hide password" : "Show password"}
                disabled={submitting}
                onPress={() => setRevealed((show) => !show)}
                style={styles.reveal}
              >
                <NativeIcon name={revealed ? "eye.slash" : "eye"} color={c.quiet} size={19} />
              </Pressable>
            </View>
            <SignInButton
              label="Sign in with email"
              showArrow={false}
              disabled={!canSubmit}
              loading={busy === "password"}
              onPress={submitPassword}
            />
            {errorNote}
          </View>
          <View style={[styles.divider, { backgroundColor: c.border }]} />
          <View style={styles.providers}>
            {Platform.OS === "ios" ? (
              // Not Apple's own button: it sets its own type size and logo
              // position. Apple allows a custom one with its logo and title.
              <SignInButton
                label="Sign in with Apple"
                tone="provider"
                icon={
                  // Apple's artwork carries its own padding and must be as tall
                  // as the button, so it overhangs the slot the marks share.
                  <View style={styles.providerIcon}>
                    <Image
                      source={require("../assets/icons/apple-mark.png")}
                      style={styles.appleMark}
                      resizeMode="contain"
                    />
                  </View>
                }
                disabled={submitting}
                loading={busy === "apple"}
                onPress={() => authenticate({ kind: "apple" })}
              />
            ) : null}
            <SignInButton
              label="Sign in with Google"
              tone="provider"
              icon={
                <Image
                  source={require("../assets/icons/google-mark.png")}
                  style={{ width: 20, height: 20 }}
                  resizeMode="contain"
                />
              }
              disabled={submitting}
              loading={busy === "google"}
              onPress={() => authenticate({ kind: "oauth", provider: "google" })}
            />
            <SignInButton
              label="Sign in with GitHub"
              tone="provider"
              icon={
                <Image
                  source={require("../assets/icons/github-mark.png")}
                  style={{ width: 20, height: 20, tintColor: PROVIDER_INK }}
                  resizeMode="contain"
                />
              }
              disabled={submitting}
              loading={busy === "github"}
              onPress={() => authenticate({ kind: "oauth", provider: "github" })}
            />
          </View>
        </>
      ) : (
        <View style={styles.actions}>
          <Text style={[styles.body, { color: c.quiet }]}>
            Sign in in your browser, then return to the app.
          </Text>
          <SignInButton
            label="Continue"
            disabled={submitting}
            loading={busy === "browser"}
            onPress={() => authenticate()}
          />
          {errorNote}
        </View>
      )}
    </SignInFrame>
  );
}

const styles = StyleSheet.create({
  scroll: { flexGrow: 1 },
  column: { width: "100%", maxWidth: 396, alignSelf: "center" },
  hero: { overflow: "hidden", backgroundColor: HERO },
  // Keep the Duo cover display's status cluster on the dark header even
  // when the brand is the only content there.
  brandOnlyHero: { minHeight: 168, justifyContent: "center" },
  heroArt: { position: "absolute", top: -74, right: -62, width: 260, height: 252 },
  orbitOuter: {
    position: "absolute",
    top: 20,
    right: 12,
    width: 244,
    height: 210,
    borderRadius: 140,
    transform: [{ rotate: "-28deg" }],
    borderWidth: 1,
    borderColor: "#314E7C",
  },
  orbitInner: {
    position: "absolute",
    top: 52,
    right: 27,
    width: 193,
    height: 141,
    borderRadius: 120,
    transform: [{ rotate: "-28deg" }],
    borderWidth: 1,
    borderColor: "#45447D",
  },
  orbitPoint: {
    position: "absolute",
    top: 159,
    left: 27,
    width: 7,
    height: 7,
    borderRadius: 4,
    backgroundColor: "#57A9FF",
  },
  brand: { alignSelf: "flex-start", flexDirection: "row", alignItems: "center", gap: 9 },
  centerBrand: { alignSelf: "center" },
  wordmark: { color: "#F7FAFF", fontSize: 23, letterSpacing: -0.65, fontWeight: "700" },
  largeWordmark: { fontSize: 38, letterSpacing: -1.1 },
  heroText: { gap: 7 },
  title: { color: "#F7FAFF", fontSize: 40, letterSpacing: -1.7, fontWeight: "700" },
  compactTitle: { fontSize: 34, letterSpacing: -1.25 },
  subtitle: { color: HERO_COPY, fontSize: 16, lineHeight: 23 },
  panel: {
    flexGrow: 1,
    marginTop: -13,
    borderTopLeftRadius: 22,
    borderTopRightRadius: 22,
    paddingTop: 24,
  },
  form: { gap: 14 },
  inputShell: {
    flexDirection: "row",
    alignItems: "center",
    minHeight: 50,
    borderWidth: 1,
    borderRadius: 11,
  },
  input: { flex: 1, minHeight: 48, paddingHorizontal: 13, paddingVertical: 10, fontSize: 16 },
  reveal: { width: 46, minHeight: 46, alignItems: "center", justifyContent: "center" },
  button: {
    minHeight: 49,
    paddingVertical: 12,
    paddingHorizontal: 14,
    borderWidth: 1,
    borderRadius: 11,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "center",
    gap: 9,
  },
  buttonContent: { flexShrink: 1, flexDirection: "row", alignItems: "center", gap: 9 },
  providerIcon: { width: 20, height: 20, alignItems: "center", justifyContent: "center" },
  appleMark: { width: 34.5, height: 49 },
  buttonText: { flexShrink: 1, textAlign: "center", fontWeight: "600", fontSize: 16 },
  divider: { height: StyleSheet.hairlineWidth, marginVertical: 18 },
  providers: { gap: 9 },
  notice: {
    flexDirection: "row",
    gap: 8,
    alignItems: "center",
    borderWidth: 1,
    borderRadius: 10,
    padding: 10,
  },
  error: { flex: 1, fontSize: 14, lineHeight: 20 },
  body: { fontSize: 16, lineHeight: 23 },
  actions: { gap: 12 },
});
