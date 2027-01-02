import { DEFAULT_COPY_PATHS, normalizeWorkspaceName } from "@reliantlabs/app-core/workspace-create";
import { randomUUID } from "expo-crypto";
import { useEffect, useRef, useState } from "react";
import {
  KeyboardAvoidingView,
  Modal,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
} from "react-native";
import { SafeAreaProvider, SafeAreaView } from "react-native-safe-area-context";
import { useQueryClient } from "@tanstack/react-query";
import { WorktreeStatus, type Worktree } from "../gen/reliant/v1/worktree_pb";
import { worktrees } from "../lib/chats";
import { usePalette } from "../lib/theme";

/** Creates without changing the current chat or workspace selection. */
export function CreateWorkspace({
  projectId,
  attemptKeys,
  onClose,
  onCreated,
  embedded = false,
}: {
  projectId: string;
  attemptKeys: Map<string, string>;
  onClose: () => void;
  onCreated?: (worktree: Worktree) => void;
  embedded?: boolean;
}) {
  const c = usePalette();
  const client = useQueryClient();
  const [name, setName] = useState("");
  const [base, setBase] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [attempted, setAttempted] = useState(false);
  const [result, setResult] = useState<WorktreeStatus>();
  const inFlight = useRef(false);
  const live = useRef(true);
  useEffect(() => {
    live.current = true;
    return () => {
      live.current = false;
    };
  }, []);
  const finalName = normalizeWorkspaceName(name);
  const submit = async () => {
    if (!finalName || inFlight.current) return;
    inFlight.current = true;
    setAttempted(true);
    setBusy(true);
    setError("");
    try {
      const scope = JSON.stringify([projectId, finalName, base.trim()]);
      const key = attemptKeys.get(scope) ?? randomUUID();
      attemptKeys.set(scope, key);
      const response = await worktrees.createWorktree({
        projectId,
        name: finalName,
        branch: finalName,
        baseBranch: base.trim() || undefined,
        copyFiles: [...DEFAULT_COPY_PATHS],
        force: false,
        idempotencyKey: key,
      });
      if (!response.worktree) throw new Error("No workspace returned");
      void client.invalidateQueries({ queryKey: ["chat-worktrees", projectId] });
      if (!live.current) return;
      setBusy(false);
      setResult(response.worktree.status);
      onCreated?.(response.worktree);
    } catch (err) {
      if (!live.current) return;
      setError(err instanceof Error ? err.message : "Could not create workspace");
      setBusy(false);
      inFlight.current = false;
    }
  };
  const content = (
    <SafeAreaProvider style={styles.fill}>
      <SafeAreaView
        style={[styles.fill, { backgroundColor: c.background }]}
        accessibilityViewIsModal
      >
        <KeyboardAvoidingView
          style={styles.fill}
          behavior={Platform.OS === "ios" ? "padding" : undefined}
        >
          <ScrollView contentContainerStyle={styles.content} keyboardShouldPersistTaps="handled">
            <Text accessibilityRole="header" style={[styles.title, { color: c.ink }]}>
              New workspace
            </Text>
            <Text style={{ color: c.quiet }}>Name (also the new branch)</Text>
            <TextInput
              accessibilityLabel="Workspace name"
              value={name}
              onChangeText={setName}
              editable={!attempted}
              autoCapitalize="none"
              autoCorrect={false}
              style={[styles.input, { color: c.ink, borderColor: c.border }]}
            />
            <Text style={{ color: c.quiet }}>Base branch (optional)</Text>
            <TextInput
              accessibilityLabel="Base branch"
              value={base}
              onChangeText={setBase}
              editable={!attempted}
              autoCapitalize="none"
              autoCorrect={false}
              style={[styles.input, { color: c.ink, borderColor: c.border }]}
            />
            <Text style={{ color: c.quiet }}>
              A base branch you enter applies to all repositories in this project. Leave it blank to
              use each repository’s default branch.
            </Text>
            {result !== undefined ? (
              <Text accessibilityLiveRegion="polite" style={{ color: c.ink }}>
                {result === WorktreeStatus.CREATING
                  ? "Workspace accepted; creation continues in the background."
                  : result === WorktreeStatus.ACTIVE
                    ? "Workspace is ready."
                    : "Workspace was recorded; check its status before using it."}
              </Text>
            ) : null}
            {error ? (
              <Text accessibilityRole="alert" style={{ color: c.danger }}>
                {error}
                {"\n"}The request may have succeeded. Retry safely with the same details, or close
                and check workspaces.
              </Text>
            ) : null}
            {result === undefined ? (
              <Pressable
                accessibilityRole="button"
                accessibilityLabel={
                  busy
                    ? "Creating workspace"
                    : attempted
                      ? "Retry creating workspace"
                      : "Create workspace"
                }
                accessibilityState={{ disabled: busy || !finalName }}
                disabled={busy || !finalName}
                onPress={() => void submit()}
                style={styles.button}
              >
                <Text style={{ color: c.action }}>
                  {busy ? "Creating…" : attempted ? "Retry" : "Create workspace"}
                </Text>
              </Pressable>
            ) : null}
            <Pressable
              accessibilityRole="button"
              accessibilityLabel="Close new workspace"
              disabled={busy}
              onPress={onClose}
              style={styles.button}
            >
              <Text style={{ color: c.action }}>Close</Text>
            </Pressable>
          </ScrollView>
        </KeyboardAvoidingView>
      </SafeAreaView>
    </SafeAreaProvider>
  );
  if (embedded) return content;
  return (
    <Modal
      visible
      animationType="slide"
      supportedOrientations={["portrait", "portrait-upside-down", "landscape"]}
      onRequestClose={() => {
        if (!busy) onClose();
      }}
    >
      {content}
    </Modal>
  );
}

const styles = StyleSheet.create({
  fill: { flex: 1, minHeight: 0 },
  content: { padding: 24, gap: 12 },
  title: { fontSize: 20, fontWeight: "600" },
  input: { borderWidth: 1, borderRadius: 8, minHeight: 48, paddingHorizontal: 12 },
  button: { minHeight: 48, justifyContent: "center" },
});
