// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// The sign-in screen. There is no form: signing in opens the system browser
// on the login broker's sign-in and consent pages (never a webview), and the
// app gets back an opaque session. Restyle it freely; keep the call to
// signIn() and the handling of its error codes.
import { useState } from "react";
import * as WebBrowser from "expo-web-browser";
import { ActivityIndicator, Pressable, StyleSheet, Text, View } from "react-native";

import { HandoffError } from "../src/lib/auth/handoff";
import { useAuth } from "../src/lib/auth/use-auth";
import { SETUP_URL } from "../src/lib/auth/readiness";

function messageFor(err: unknown): string | null {
  if (err instanceof HandoffError) {
    // Closing the browser is a choice, not an error.
    if (err.code === "cancelled") return null;
    return err.message;
  }
  return "Sign-in failed. Try again.";
}

export default function SignIn() {
  const { signIn, readiness, refresh, logout } = useAuth();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const onPress = async () => {
    setBusy(true);
    setError(null);
    try {
      await signIn();
    } catch (err) {
      setError(messageFor(err));
    } finally {
      setBusy(false);
    }
  };

  if (readiness === "incomplete" || readiness === "unavailable") {
    const retry = async () => {
      setBusy(true);
      try { await refresh(); } finally { setBusy(false); }
    };
    const setup = async () => {
      setBusy(true);
      try {
        await WebBrowser.openBrowserAsync(SETUP_URL);
        await refresh();
      } finally { setBusy(false); }
    };
    return (
      <View style={styles.container}>
        <Text style={styles.title}>{readiness === "incomplete" ? "Finish setup" : "Setup unavailable"}</Text>
        <Text style={styles.hint}>{readiness === "incomplete" ? "Finish setting up your account on the web, then return here." : "We couldn't check your setup. Try again."}</Text>
        {readiness === "incomplete" ? <Pressable accessibilityRole="button" disabled={busy} onPress={setup} style={styles.button}><Text style={styles.buttonText}>Finish setup on web</Text></Pressable> : null}
        <Pressable accessibilityRole="button" disabled={busy} onPress={retry} style={styles.button}><Text style={styles.buttonText}>Retry</Text></Pressable>
        <Pressable accessibilityRole="button" disabled={busy} onPress={() => void logout()}><Text>Sign out</Text></Pressable>
      </View>
    );
  }

  return (
    <View style={styles.container}>
      <Text style={styles.title}>Sign in</Text>
      <Text style={styles.hint}>You will sign in in your browser and come back here.</Text>
      <Pressable accessibilityRole="button" disabled={busy} onPress={onPress} style={styles.button}>
        {busy ? (
          <ActivityIndicator color="#fff" />
        ) : (
          <Text style={styles.buttonText}>Continue</Text>
        )}
      </Pressable>
      {error ? (
        <Text accessibilityRole="alert" style={styles.error}>
          {error}
        </Text>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  container: { flex: 1, alignItems: "center", justifyContent: "center", padding: 24 },
  title: { fontSize: 28, fontWeight: "bold", marginBottom: 8 },
  hint: { fontSize: 14, color: "#666", textAlign: "center", marginBottom: 24 },
  button: {
    minWidth: 200,
    alignItems: "center",
    paddingVertical: 14,
    borderRadius: 8,
    backgroundColor: "#111",
  },
  buttonText: { color: "#fff", fontWeight: "600", fontSize: 16 },
  error: { marginTop: 16, color: "#b3261e", textAlign: "center" },
});
