// Copyright (c) 2025 Reliant Labs
import { useState } from "react";
import { Pressable, StyleSheet, Text, TextInput, View } from "react-native";
import type { Input } from "../gen/reliant/v1/workflow_v2_pb";
import { usePalette } from "../lib/theme";
import {
  nativeWorkflowSettings,
  nativeWorkflowSettingValue,
  parseWorkflowSettingText,
  type WorkflowScalarField,
  type WorkflowScalarValue,
} from "../lib/workflow-settings";

type Props = {
  inputs: Record<string, Input>;
  /** Already-flat view of the current workflow's values. Also key by scope at mount. */
  values: Readonly<Record<string, unknown>>;
  excludedNames: readonly string[];
  resettableNames?: readonly string[];
  disabled?: boolean;
  /** `undefined` removes the flat override. The host owns persistence and scope. */
  onValueChange: (name: string, value: WorkflowScalarValue | undefined) => void;
};

/** Standalone form content; its host owns navigation, data loading and permissions. */
export function ComposerWorkflowSettings({
  inputs,
  values,
  excludedNames,
  resettableNames,
  disabled,
  onValueChange,
}: Props) {
  const colors = usePalette();
  const groups = nativeWorkflowSettings(inputs, excludedNames);
  if (!groups.length)
    return <Text style={{ color: colors.quiet }}>No supported extra settings.</Text>;
  return (
    <View style={styles.stack}>
      {groups.map(({ group, label, params }) => (
        <View key={group} style={styles.stack}>
          <Text accessibilityRole="header" style={[styles.label, { color: colors.ink }]}>
            {label}
          </Text>
          {params.map(([name, field]) => (
            <ScalarSetting
              key={JSON.stringify([name, field])}
              name={name}
              field={field}
              value={nativeWorkflowSettingValue(values, name, field)}
              canReset={
                resettableNames
                  ? resettableNames.includes(name)
                  : Object.prototype.hasOwnProperty.call(values, name) && values[name] !== undefined
              }
              disabled={disabled}
              onChange={(value) => onValueChange(name, value)}
            />
          ))}
        </View>
      ))}
    </View>
  );
}

function ScalarSetting({
  name,
  field,
  value,
  canReset,
  disabled = false,
  onChange,
}: {
  name: string;
  field: WorkflowScalarField;
  value: WorkflowScalarValue | undefined;
  canReset: boolean;
  disabled?: boolean;
  onChange: (value: WorkflowScalarValue | undefined) => void;
}) {
  const colors = usePalette();
  const [draft, setDraft] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const choices =
    field.type === "boolean"
      ? [
          { label: "Off", value: false },
          { label: "On", value: true },
        ]
      : field.type === "enum"
        ? field.options.map((option) => ({ label: option || "(Empty string)", value: option }))
        : null;
  const button = { borderColor: colors.border };
  const apply = () => {
    if (disabled || draft === null || (field.type !== "string" && field.type !== "number")) return;
    const parsed = parseWorkflowSettingText(field, draft);
    if ("error" in parsed) {
      setError(parsed.error);
      return;
    }
    setDraft(null);
    setError(null);
    onChange(parsed.value);
  };
  return (
    <View style={[styles.field, { borderColor: colors.border }]}>
      <Text style={[styles.label, { color: colors.ink }]}>{name}</Text>
      {field.description ? <Text style={{ color: colors.quiet }}>{field.description}</Text> : null}
      {choices ? (
        <View accessibilityRole="radiogroup" style={styles.buttons}>
          {choices.map((choice) => (
            <Pressable
              key={String(choice.value)}
              accessibilityRole="radio"
              accessibilityLabel={`${name}: ${choice.label}`}
              accessibilityState={{ checked: value === choice.value, disabled }}
              disabled={disabled}
              onPress={() => {
                if (!disabled) onChange(choice.value);
              }}
              style={[
                styles.button,
                button,
                value === choice.value && { borderColor: colors.action },
              ]}
            >
              <Text style={{ color: value === choice.value ? colors.action : colors.ink }}>
                {choice.label}
              </Text>
            </Pressable>
          ))}
        </View>
      ) : (
        <View style={styles.stack}>
          <TextInput
            accessibilityLabel={name}
            value={draft ?? (value === undefined ? "" : String(value))}
            placeholder={value === undefined ? "Not set" : undefined}
            placeholderTextColor={colors.quiet}
            editable={!disabled}
            autoCapitalize="none"
            autoCorrect={false}
            onChangeText={(text) => {
              if (!disabled) {
                setDraft(text);
                setError(null);
              }
            }}
            onSubmitEditing={apply}
            style={[styles.button, button, { color: colors.ink }]}
          />
          {error && !disabled ? (
            <Text accessibilityRole="alert" style={{ color: colors.danger }}>
              {error}
            </Text>
          ) : null}
          {draft !== null && !disabled ? (
            <Pressable
              accessibilityRole="button"
              accessibilityLabel={`Apply ${name}`}
              onPress={apply}
              style={[styles.button, button]}
            >
              <Text style={{ color: colors.action }}>Apply</Text>
            </Pressable>
          ) : null}
        </View>
      )}
      {canReset && !disabled ? (
        <Pressable
          accessibilityRole="button"
          accessibilityLabel={`Clear ${name} override`}
          onPress={() => {
            setDraft(null);
            setError(null);
            onChange(undefined);
          }}
          style={[styles.button, button]}
        >
          <Text style={{ color: colors.action }}>Clear override</Text>
        </Pressable>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  stack: { gap: 8 },
  field: { borderWidth: StyleSheet.hairlineWidth, borderRadius: 10, padding: 12, gap: 8 },
  label: { fontSize: 15, fontWeight: "600" },
  buttons: { flexDirection: "row", flexWrap: "wrap", gap: 8 },
  button: {
    minHeight: 44,
    justifyContent: "center",
    paddingHorizontal: 12,
    borderWidth: 1,
    borderRadius: 8,
  },
});
