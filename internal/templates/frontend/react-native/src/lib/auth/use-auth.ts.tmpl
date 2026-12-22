// yours: scaffolded once, never touched again — forge will not overwrite this file
//
// useAuth() — read the app's auth state anywhere under <AuthContextProvider>
// (./context.tsx, which owns how the session is held). The context object and
// its hook live apart from the provider component so Fast Refresh can hot-swap
// the provider.
import { createContext, useContext } from "react";

/** Who is signed in. Presentation only: it decides what to SHOW, never what is ALLOWED. */
export interface Identity {
  authenticated: boolean;
  email?: string;
  name?: string;
  subject?: string;
}

export interface AuthContextValue {
  identity: Identity;
  isAuthenticated: boolean;
  /** True until the first identity check completes. */
  isLoading: boolean;
  /** Re-ask the server who is signed in. */
  refresh: () => Promise<void>;
  /**
   * Sign in through the system browser (the login broker's handoff). Resolves
   * when signed in; rejects with a HandoffError (./handoff) that says why not.
   */
  signIn: () => Promise<void>;
  /** Ends this app's session on the server and in the browser, and wipes it here. */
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
