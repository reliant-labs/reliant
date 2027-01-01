import * as SecureStore from "expo-secure-store";
import { Platform } from "react-native";
import {
  machineFilterPreferenceScope,
  parseMachineFilter,
  serializeMachineFilter,
} from "@reliantlabs/app-core/machine-filter-preference";
import type { MachineFilter } from "@reliantlabs/app-core/machine-filter";
import { sessionKey } from "./auth/session-store";
import { apiBaseUrl } from "./connect";

export function recentMachinePreferenceKey(subject: string, orgId: string): string {
  return `recent-machines.${sessionKey(machineFilterPreferenceScope(apiBaseUrl, subject, orgId))}`;
}

const writes = new Map<string, Promise<void>>();

export async function loadRecentMachinePreference(key: string): Promise<MachineFilter> {
  if (Platform.OS === "web") return null;
  try {
    // Reads after a write must observe its result, even when SecureStore is slow.
    await writes.get(key);
    return parseMachineFilter(await SecureStore.getItemAsync(key));
  } catch {
    return null;
  }
}

export function saveRecentMachinePreference(key: string, value: MachineFilter): void {
  if (Platform.OS === "web") return;
  const encoded = serializeMachineFilter(value);
  const pending = (writes.get(key) ?? Promise.resolve())
    .catch(() => {})
    .then(() =>
      SecureStore.setItemAsync(key, encoded, {
        keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY,
      }),
    )
    .catch(() => {});
  writes.set(key, pending);
  void pending.finally(() => {
    if (writes.get(key) === pending) writes.delete(key);
  });
}
