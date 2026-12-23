// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// Shown for a link or route the app has no screen for. Restyle it freely.
import { Link, Stack } from "expo-router";
import { StyleSheet, Text, View } from "react-native";

export default function NotFound() {
  return (
    <>
      <Stack.Screen options={{ title: "Not found" }} />
      <View style={styles.container}>
        <Text style={styles.title}>This screen does not exist</Text>
        <Text style={styles.hint}>The link may be out of date.</Text>
        <Link href="/" style={styles.link}>
          Back home
        </Link>
      </View>
    </>
  );
}

const styles = StyleSheet.create({
  container: { flex: 1, alignItems: "center", justifyContent: "center", padding: 24 },
  title: { fontSize: 20, fontWeight: "bold", marginBottom: 8 },
  hint: { fontSize: 14, color: "#666", textAlign: "center", marginBottom: 24 },
  link: { fontSize: 16, fontWeight: "600", color: "#111", paddingVertical: 12 },
});
