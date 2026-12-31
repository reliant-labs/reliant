// Copyright (c) 2026 Reliant Labs

import { useEffect } from "react";
import { useNavigate } from "@tanstack/react-router";
import { toast } from "sonner";

import { useAuthIdentity } from "@/lib/auth/use-auth";
import { useLocalSignInRefused } from "@/lib/localMachine";
import { logger } from "@/lib/logger";
import { authPath, upgradePath } from "@/lib/paths";
import { useAuthStore } from "@/store/authStore";

const TOAST_ID = "local-sign-in-refused";

/**
 * Tells the person in the desktop app that the server refuses this computer's
 * sign-in, and signs them out, which is what gets it a new token. It goes away
 * by itself once the computer is connected again. A guest would lose their work
 * by signing out, so they are sent to save their account first.
 *
 * Renders nothing itself. Mounted once, in RootShell.
 */
export function LocalSignInWatch() {
  const navigate = useNavigate();
  const refused = useLocalSignInRefused();
  const identity = useAuthIdentity();
  const signedIn = identity !== null;
  const guest = identity?.isAnonymous === true;

  useEffect(() => {
    if (!refused || !signedIn) return;
    const signOut = async () => {
      try {
        await useAuthStore.getState().signOut();
        void navigate({ to: authPath(), search: { redirect: undefined } });
      } catch (error) {
        logger.warn("[LocalSignInWatch] sign out failed", error);
        toast.error("Couldn't sign out. Please try again.");
      }
    };
    toast.warning("This computer's sign-in is no longer valid", {
      id: TOAST_ID,
      duration: Infinity,
      description: guest
        ? "Save your account first, then sign out and in again to reconnect it. Signing out before that loses your work."
        : "Sign out and in again to reconnect it.",
      action: guest
        ? {
            label: "Save account",
            onClick: () => {
              const returnTo = window.location.pathname + window.location.search;
              void navigate({ to: upgradePath(), search: { returnTo } });
            },
          }
        : { label: "Sign out", onClick: () => void signOut() },
    });
    return () => void toast.dismiss(TOAST_ID);
  }, [refused, signedIn, guest, navigate]);

  return null;
}
