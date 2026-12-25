// Copyright (c) 2026 Reliant Labs

/**
 * The Admin actions area's states: a control plane that does not serve
 * AdminActionsService yet, an environment that leaves admin actions off (the
 * default), a release that declares none, and the environment-wide reasons
 * nothing can run. Each says what turns it on and where.
 */

import type { ReactNode } from "react";
import { PlugZap, Power, SquareTerminal, TriangleAlert } from "lucide-react";

import { ObsError, StateFrame } from "../Observability/ObsStates";
import { readErrorKind, whyNotText } from "./adminActionsModel";
import type { AdminUnavailable } from "@/services/controlPlane/adminActions/adminActionsApi";

function Snippet({ children }: { children: ReactNode }) {
  return <pre className="mt-1 overflow-x-auto rounded-md border border-border bg-surface px-3 py-2 font-mono text-code text-ink">{children}</pre>;
}

/** Unimplemented (or Unavailable "not configured"): this control plane has no AdminActionsService handlers yet. */
export function AdminActionsNotServed() {
  return (
    <StateFrame icon={<PlugZap className="h-4 w-4" />} title="This control plane doesn't serve admin actions yet" testId="admin-actions-not-served">
      <p>
        Admin actions are the rpcs your app declares with <code className="font-mono text-ink">(forge.v1.method).admin</code>, run from here
        with a reason, a confirmation and an audit record. Your app&apos;s declarations are kept; the actions appear here once the control plane
        runs them.
      </p>
    </StateFrame>
  );
}

/** The environment's KCL leaves admin actions off: the default. */
export function AdminActionsOff({ env }: { env: string }) {
  return (
    <StateFrame icon={<Power className="h-4 w-4" />} title={`Admin actions are off for ${env}`} testId="admin-actions-off">
      <p>Each environment turns them on in its KCL, and says who may run which action:</p>
      <Snippet>
        {`admin_actions = forge.AdminActions {
    enabled = True
    roles = {support = forge.AdminRole {members = ["you@example.com"]}}
}`}
      </Snippet>
      <p>
        Set it on {env}&apos;s <code className="font-mono text-ink">Bundle.admin_actions</code> in <code className="font-mono text-ink">deploy/kcl/{env}/main.k</code>,
        then deploy {env}.
      </p>
    </StateFrame>
  );
}

/** Enabled, and the running release declares no action. */
export function NoAdminActions({ env }: { env: string }) {
  return (
    <StateFrame icon={<SquareTerminal className="h-4 w-4" />} title={`${env}'s release declares no admin actions`} testId="admin-actions-none">
      <p>An rpc becomes an action when its proto says so, with the roles that may run it:</p>
      <Snippet>
        {`rpc RefundOrder(RefundOrderRequest) returns (RefundOrderResponse) {
  option (forge.v1.method).admin = {label: "Refund order", roles: ["billing"]};
}`}
      </Snippet>
      <p>Run reliant forge generate, then deploy {env}: its actions are listed here.</p>
    </StateFrame>
  );
}

/** Nothing can run in the environment, for a reason of the environment's: shown above the list. */
export function EnvironmentUnavailable({ reason, env }: { reason: AdminUnavailable; env: string }) {
  if (reason === "none") return null;
  return (
    <StateFrame icon={<TriangleAlert className="h-4 w-4" />} title={`Actions can't run in ${env} right now`} testId="admin-actions-env-unavailable">
      <p>{whyNotText(reason, env)}</p>
    </StateFrame>
  );
}

/** A failed read: not served, or the area's error. */
export function AdminActionsError({ error, subject, onRetry, retrying }: { error: unknown; subject: string; onRetry?: () => void; retrying?: boolean }) {
  if (readErrorKind(error) === "not-served") return <AdminActionsNotServed />;
  return <ObsError error={error} subject={subject} onRetry={onRetry} retrying={retrying} />;
}
