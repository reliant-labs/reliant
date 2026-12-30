import * as SecureStore from "expo-secure-store";
import { Platform } from "react-native";
import { sessionKey } from "./auth/session-store";
import { CLOUD_ISSUER } from "./auth/cloud";

const key = (subject: string) =>
  `selected-org.${sessionKey(JSON.stringify([CLOUD_ISSUER, subject]))}`;
const writes = new Map<string, Promise<void>>();

export async function loadOrganizationPreference(subject: string): Promise<string | null> {
  if (Platform.OS === "web") return null;
  return SecureStore.getItemAsync(key(subject)).catch(() => null);
}

export function saveOrganizationPreference(subject: string, orgId: string | null): void {
  if (Platform.OS === "web") return;
  const pending = (writes.get(subject) ?? Promise.resolve())
    .catch(() => {})
    .then(() =>
      orgId === null
        ? SecureStore.deleteItemAsync(key(subject))
        : SecureStore.setItemAsync(key(subject), orgId, {
            keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY,
          }),
    )
    .catch(() => {});
  writes.set(subject, pending);
  void pending.finally(() => {
    if (writes.get(subject) === pending) writes.delete(subject);
  });
}
