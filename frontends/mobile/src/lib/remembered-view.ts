import * as SecureStore from "expo-secure-store";
import { useEffect, useState } from "react";
import { Platform } from "react-native";

import { sessionKey } from "./auth/session-store";
import { apiBaseUrl } from "./connect";

const writes = new Map<string, Promise<void>>();

async function load(key: string): Promise<string | null> {
  if (Platform.OS === "web") return null;
  // A read after a write must see its result, even when SecureStore is slow.
  await writes.get(key);
  try {
    return await SecureStore.getItemAsync(key);
  } catch {
    return null;
  }
}

function save(key: string, value: string) {
  if (Platform.OS === "web") return;
  const write = (writes.get(key) ?? Promise.resolve())
    .then(() =>
      SecureStore.setItemAsync(key, value, {
        keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY,
      }),
    )
    .catch(() => {});
  writes.set(key, write);
}

/**
 * How a person left a screen, kept per person and organization on this phone.
 * `parse` turns what was stored (or null) into a view and never throws.
 * SecureStore holds small values: keep a view under about 2 KB.
 */
export function useRememberedView<T extends object>(
  name: string,
  subject: string,
  orgId: string | undefined,
  parse: (raw: string | null) => T,
  stored: (view: T) => T = (view) => view,
) {
  const key = subject
    ? `${name}.${sessionKey(JSON.stringify([apiBaseUrl, subject, orgId ?? ""]))}`
    : null;
  const [state, setState] = useState<{ key: string | null; view: T; changed?: true } | null>(null);
  const settled = state?.key === key;
  const view = settled ? state.view : parse(null);
  useEffect(() => {
    if (!key) return;
    let cancelled = false;
    void load(key).then((raw) => {
      if (cancelled) return;
      // A choice made before the read came back is the newer one.
      setState((current) =>
        current?.key === key && current.changed ? current : { key, view: parse(raw) },
      );
    });
    return () => {
      cancelled = true;
    };
  }, [key, parse]);
  const change = (patch: Partial<T>) => {
    const next = { ...view, ...patch };
    setState({ key, view: next, changed: true });
    if (key) save(key, JSON.stringify(stored(next)));
  };
  /** `ready` is false only while the stored view is still being read. */
  return { view, change, ready: settled || !key };
}
