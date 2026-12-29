// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// First-party sign-in offers provider and password choices; other modes use
// the existing system-browser handoff.
import { useState } from "react";
import * as WebBrowser from "expo-web-browser";
import { ActivityIndicator, Pressable, StyleSheet, Text, TextInput, View } from "react-native";

import { HandoffError } from "../src/lib/auth/handoff";
import { PERSON_MODE, type PersonSignInMethod } from "../src/lib/auth/person";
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
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");

  const onPress = async (method?: PersonSignInMethod) => {
    setBusy(true);
    setError(null);
    try {
      await signIn(method);
    } catch (err) {
      setError(messageFor(err));
    } finally {
      if (method?.kind === "password") setPassword("");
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
      {PERSON_MODE ? (
        <>
          <Text style={styles.hint}>Choose how to sign in.</Text>
          <Pressable accessibilityRole="button" disabled={busy} onPress={() => void onPress({ kind: "oauth", provider: "google" })} style={styles.button}>
            <Text style={styles.buttonText}>Continue with Google</Text>
          </Pressable>
          <Pressable accessibilityRole="button" disabled={busy} onPress={() => void onPress({ kind: "oauth", provider: "github" })} style={styles.button}>
            <Text style={styles.buttonText}>Continue with GitHub</Text>
          </Pressable>
          <TextInput accessibilityLabel="Email" autoCapitalize="none" autoCorrect={false} autoComplete="email" keyboardType="email-address" placeholder="Email" editable={!busy} value={email} onChangeText={setEmail} style={styles.input} />
          <TextInput accessibilityLabel="Password" autoCapitalize="none" autoCorrect={false} autoComplete="current-password" secureTextEntry placeholder="Password" editable={!busy} value={password} onChangeText={setPassword} style={styles.input} />
          <Pressable accessibilityRole="button" disabled={busy || !email.trim() || !password} onPress={() => void onPress({ kind: "password", email: email.trim(), password })} style={styles.button}>
            {busy ? <ActivityIndicator color="#fff" /> : <Text style={styles.buttonText}>Sign in with email</Text>}
          </Pressable>
        </>
      ) : (
        <>
          <Text style={styles.hint}>You will sign in in your browser and come back here.</Text>
          <Pressable accessibilityRole="button" disabled={busy} onPress={() => void onPress()} style={styles.button}>
            {busy ? <ActivityIndicator color="#fff" /> : <Text style={styles.buttonText}>Continue</Text>}
          </Pressable>
        </>
      )}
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
    marginBottom: 12,
  },
  input: { minWidth: 200, borderWidth: 1, borderColor: "#888", borderRadius: 8, padding: 12, marginBottom: 12 },
  buttonText: { color: "#fff", fontWeight: "600", fontSize: 16 },
  error: { marginTop: 16, color: "#b3261e", textAlign: "center" },
});
