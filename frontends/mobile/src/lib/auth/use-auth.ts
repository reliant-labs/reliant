// yours: scaffolded once, never touched again — forge will not overwrite this file
//
// useAuth() — read the app's auth state anywhere under <AuthContextProvider>
// (./context.tsx, which owns how the session is held). The context object and
// its hook live apart from the provider component so Fast Refresh can hot-swap
// the provider.
import { createContext, useContext } from "react";
import type { PersonSignInMethod } from "./person";

/** Who is signed in. Presentation only: it decides what to SHOW, never what is ALLOWED. */
export interface Identity {
  authenticated: boolean;
  email?: string;
  name?: string;
  subject?: string;
  orgId?: string;
  readOnly?: boolean;
}

export interface AuthContextValue {
  identity: Identity;
  isAuthenticated: boolean;
  /** True until the first identity check completes. */
  isLoading: boolean;
  /** First-party companion readiness, separate from credential validity. */
  readiness: import("./readiness").Readiness | null;
  /** Re-ask the server who is signed in. */
  refresh: () => Promise<void>;
  /**
   * Sign in, optionally choosing a first-party method. Rejects with a
   * HandoffError (./handoff) if the attempt could not complete.
   */
  signIn: (method?: PersonSignInMethod) => Promise<void>;
  /** Forgets the device credential and attempts to end its server session. */
  logout: () => Promise<void>;
}

export const AuthContext = createContext<AuthContextValue | null>(null);

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within an AuthContextProvider");
  }
  return ctx;
}
