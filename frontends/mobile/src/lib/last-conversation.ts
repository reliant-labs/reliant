import * as SecureStore from "expo-secure-store";
import { Platform } from "react-native";
import { sessionKey } from "./auth/session-store";
import { apiBaseUrl } from "./connect";

const keyFor = (subject: string) => `last-chat.${sessionKey(`${apiBaseUrl}/${subject}`)}`;
const validID = (id: string | null): id is string => !!id && /^[A-Za-z0-9_-]{1,64}$/.test(id);

export async function loadLastConversation(subject: string): Promise<string | null> {
  try {
    if (Platform.OS === "web") return null;
    const id = await SecureStore.getItemAsync(keyFor(subject));
    return validID(id) ? id : null;
  } catch {
    return null;
  }
}

/** Forget a chat the person put away, so the next launch does not reopen it. */
export async function forgetLastConversation(subject: string, id: string): Promise<void> {
  if ((await loadLastConversation(subject)) !== id) return;
  await SecureStore.deleteItemAsync(keyFor(subject)).catch(() => undefined);
}

export async function saveLastConversation(subject: string, id: string): Promise<void> {
  if (Platform.OS === "web" || !validID(id)) return;
  // One opaque identifier, no message text or credentials. Restore always asks
  // GetChat as the signed-in user before mounting a conversation.
  await SecureStore.setItemAsync(keyFor(subject), id, {
    keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY,
  }).catch(() => undefined);
}
