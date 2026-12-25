// Copyright (c) 2026 Reliant Labs

let navigating = false;

/** Ownership is explicit: browser reloads also dispatch Navigation API events. */
export function isAppNavigation(): boolean {
  return navigating;
}

export function withAppNavigation<T>(action: () => T): T {
  const previous = navigating;
  navigating = true;
  try {
    return action();
  } finally {
    navigating = previous;
  }
}

export function reloadApp(): void {
  withAppNavigation(() => window.location.reload());
}
