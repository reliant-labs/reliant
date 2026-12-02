// Copyright (c) 2025 Reliant Labs

// A native (or local-storage fallback) session cannot move to the canonical
// host. Carry that decision across full-page sign-in landings and reloads in
// this tab, without persisting an opt-out for future tabs or other origins.
const KEY = "reliant:auth-origin";

export function preserveAuthOrigin(): void {
  try {
    window.sessionStorage.setItem(KEY, window.location.origin);
  } catch {
    // Storage may be unavailable in restricted browsers.
  }
}

export function hasPreservedAuthOrigin(): boolean {
  try {
    return window.sessionStorage.getItem(KEY) === window.location.origin;
  } catch {
    return false;
  }
}
