// Copyright (c) 2026 Reliant Labs

import { useAuthStore } from "../store/authStore";

/**
 * Whether the auth store holds a session: the gate an authenticated read
 * mounted on the sign-in screen waits on (the shell's pickers render before a
 * session lands), rather than going out without a credential and coming back
 * 401.
 */
export function useHasAuthSession(): boolean {
  return useAuthStore((state) => !!state.session);
}
