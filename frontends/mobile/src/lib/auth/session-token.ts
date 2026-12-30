// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// The signed-in session as the transport reads it: a plain in-memory value
// with no native imports, so src/lib/connect.ts (and its tests) never touch
// secure storage. session-store.ts persists it and hydrates it at start.
// The epoch changes with every account change; code that holds a result
// across an await compares epochs and drops the result when it moved.
let current: string | null = null;
let expiresAt: number | undefined;
let epoch = 0;
const listeners = new Set<() => void>();

export function getSessionToken(): string | null {
  // Native timers can be suspended. Never attach an expired person bearer,
  // even on the first request after iOS resumes the app.
  return expiresAt !== undefined && expiresAt <= Date.now() ? null : current;
}

export function getIdentityEpoch(): number {
  return epoch;
}

export function setSessionToken(next: string | null, expiry?: number): void {
  expiresAt = expiry;
  if (next === current) return;
  current = next;
  epoch += 1;
  for (const l of [...listeners]) l();
}

/** Only for a refreshed credential belonging to the already-verified person. */
export function rotateSessionToken(next: string, expiry: number): void {
  current = next;
  expiresAt = expiry;
}

export function onSessionTokenChange(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}
