// Copyright (c) 2026 Reliant Labs

/**
 * "Sign in again" on an account whose saved sign-in stopped working:
 * StartOAuth with `reconnect_id`, which keeps the same connection, so every
 * automation that names it works again. On the web the page goes to the
 * provider and comes back here; on the desktop the button waits for the
 * system browser.
 */

import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { connectionErrorMessage, invalidateConnectionQueries, type Connection } from "@/hooks/connection-queries";
import { ConnectionOAuthCancelled, connectWithOAuth, connectsThroughSystemBrowser } from "@/lib/connection-oauth";
import { connectorsPath } from "@/lib/paths";

import Button from "../forge-ui/button";

export function SignInAgain({
  connection,
  provider,
  ariaLabel,
  variant = "primary",
}: {
  connection: Connection;
  /** Who the person signs in with, for the waiting and failure words. */
  provider: string;
  ariaLabel: string;
  variant?: "primary" | "outline";
}) {
  const [pending, setPending] = useState(false);
  const queryClient = useQueryClient();
  const inSystemBrowser = connectsThroughSystemBrowser();
  // A desktop flow waits on a loopback receiver; leaving releases it.
  const flow = useRef<AbortController | null>(null);
  useEffect(() => () => flow.current?.abort(), []);

  const start = async () => {
    const controller = new AbortController();
    flow.current = controller;
    setPending(true);
    try {
      const outcome = await connectWithOAuth(
        {
          integrationId: connection.integrationId,
          reconnectId: connection.id,
          redirectAfter: connectorsPath(),
          ownerOrgId: connection.ownerKind === "org" ? connection.orgId : undefined,
        },
        controller.signal,
      );
      if (outcome.kind === "connected") {
        invalidateConnectionQueries(queryClient);
        toast.success(`Signed in to ${provider} again`);
        setPending(false);
      }
    } catch (err) {
      if (err instanceof ConnectionOAuthCancelled) return;
      setPending(false);
      toast.error(`Could not sign in to ${provider}`, { description: connectionErrorMessage(err) });
    } finally {
      if (flow.current === controller) flow.current = null;
    }
  };

  const cancel = () => {
    flow.current?.abort();
    flow.current = null;
    setPending(false);
  };

  return (
    <span className="flex shrink-0 flex-wrap items-center gap-1.5">
      {pending && inSystemBrowser && (
        <>
          <span role="status" className="text-meta text-muted-foreground">
            Finish signing in to {provider} in your browser.
          </span>
          <Button variant="ghost" size="sm" onClick={cancel}>
            Cancel
          </Button>
        </>
      )}
      <Button variant={variant} size="sm" onClick={() => void start()} disabled={pending} aria-label={ariaLabel} className="touch:min-h-11">
        {pending ? (inSystemBrowser ? "Waiting…" : "Opening…") : "Sign in again"}
      </Button>
    </span>
  );
}
