import type { JsonValue } from "@bufbuild/protobuf";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { Modal, Pressable, ScrollView, StyleSheet, Text, View } from "react-native";
import type { Chat } from "../gen/reliant/v1/chat_pb";
import { catalog, workflows } from "../lib/chats";
import { modelInputPath, selectedModelValue } from "../lib/composer-options";
import { modelChoice } from "../lib/model-choice";
import { usePalette } from "../lib/theme";
import { NativeIcon } from "./native-icon";

export type ModelSelection = { path: string[]; value: JsonValue };

export function ComposerOptions({
  chat,
  disabled,
  selected,
  onSelect,
}: {
  chat: Chat;
  disabled: boolean;
  selected: ModelSelection | null;
  onSelect: (selection: ModelSelection) => void;
}) {
  const colors = usePalette();
  const [open, setOpen] = useState(false);
  const name = chat.selection?.workflowName || chat.workflowName || "";
  const definition = useQuery({
    queryKey: ["composer-workflow", chat.projectId, chat.worktreeId, name],
    enabled: !disabled && !!chat.projectId && !!name,
    queryFn: ({ signal }) =>
      workflows.getWorkflow(
        { projectId: chat.projectId, worktreeId: chat.worktreeId, name },
        { signal },
      ),
  });
  const path = definition.data?.parseError
    ? null
    : modelInputPath(definition.data?.workflow?.inputs);
  const models = useQuery({
    queryKey: ["chat-models", chat.orgId],
    enabled: !disabled && !!path,
    queryFn: ({ signal }) => catalog.listModels({ orgId: chat.orgId || undefined }, { signal }),
  });
  if (!path || disabled) return null;
  const choices =
    models.data?.models.flatMap((model) => {
      // The first slice offers available remote models only. Machine-scoped
      // and endpoint models need their own verified routing and picker UX.
      if (model.local) return [];
      const choice = modelChoice(model, chat.noMachine);
      return choice ? [{ ...choice, model }] : [];
    }) ?? [];
  let current: JsonValue | undefined = chat.selection?.params;
  for (const part of path) {
    current =
      current && typeof current === "object" && !Array.isArray(current) ? current[part] : undefined;
  }
  const chosen =
    selected && JSON.stringify(selected.path) === JSON.stringify(path) ? selected.value : current;
  return (
    <>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel="Model options"
        onPress={() => setOpen(true)}
        style={styles.button}
      >
        <Text style={{ color: colors.quiet }}>Model</Text>
      </Pressable>
      <Modal
        visible={open}
        animationType="slide"
        presentationStyle="pageSheet"
        onRequestClose={() => setOpen(false)}
      >
        <View style={[styles.sheet, { backgroundColor: colors.background }]}>
          <View style={styles.header}>
            <Text accessibilityRole="header" style={[styles.title, { color: colors.ink }]}>
              Model
            </Text>
            <Pressable
              accessibilityRole="button"
              accessibilityLabel="Done"
              onPress={() => setOpen(false)}
            >
              <Text style={{ color: colors.action }}>Done</Text>
            </Pressable>
          </View>
          {models.isLoading ? <Text style={{ color: colors.quiet }}>Loading models…</Text> : null}
          {models.isError ? (
            <Pressable accessibilityRole="button" onPress={() => void models.refetch()}>
              <Text style={{ color: colors.danger }}>Couldn’t load models. Tap to retry.</Text>
            </Pressable>
          ) : null}
          <ScrollView>
            {choices.map((choice) => {
              const checked = JSON.stringify(chosen) === choice.key;
              return (
                <Pressable
                  key={choice.key}
                  accessibilityRole="radio"
                  accessibilityState={{ checked }}
                  onPress={() => {
                    onSelect({
                      path,
                      value: selectedModelValue(chosen, choice.selector, choice.model),
                    });
                    setOpen(false);
                  }}
                  style={[styles.choice, { borderBottomColor: colors.border }]}
                >
                  <Text style={{ color: colors.ink, flex: 1 }}>{choice.label}</Text>
                  {checked ? <NativeIcon name="checkmark" size={17} color={colors.action} /> : null}
                </Pressable>
              );
            })}
          </ScrollView>
        </View>
      </Modal>
    </>
  );
}

const styles = StyleSheet.create({
  button: { minHeight: 44, paddingHorizontal: 10, justifyContent: "center" },
  sheet: { flex: 1, padding: 20 },
  header: {
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "space-between",
    marginBottom: 20,
  },
  title: { fontSize: 20, fontWeight: "600" },
  choice: {
    minHeight: 48,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
    borderBottomWidth: StyleSheet.hairlineWidth,
  },
});
