// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// The sign-in handoff's return path (<app id>:///auth/handoff/callback?code=…).
// A live sign-in never needs this screen: the system browser hands the redirect
// to the waiting signIn() (src/lib/auth/handoff.ts), which reads the code from
// that result. But the OS also delivers the link to the app as a deep link, and
// without a route here expo-router shows "Unmatched Route". That happens on
// Android when the redirect reaches the app's task, and for a stale link opened
// with no sign-in in flight. This route never reads or spends the code: it
// returns to where the person was, or sends them home or to sign-in.
import { useRouter } from "expo-router";
import { useEffect } from "react";

import { callbackDestination } from "../../../src/lib/auth/guard";
import { useAuth } from "../../../src/lib/auth/use-auth";

export default function SignInCallback() {
  const { isLoading, isAuthenticated } = useAuth();
  const router = useRouter();
  const destination = callbackDestination({
    isLoading,
    isAuthenticated,
    canGoBack: router.canGoBack(),
  });
  useEffect(() => {
    if (destination === "back") router.back();
    else if (destination !== "wait") router.replace(destination);
  }, [destination, router]);
  return null;
}
