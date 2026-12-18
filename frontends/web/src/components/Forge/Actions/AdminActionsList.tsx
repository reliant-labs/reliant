// Copyright (c) 2026 Reliant Labs

/**
 * One environment's admin actions: what its running release offers, grouped
 * by service, each with its policy and, when the caller cannot run it, why
 * not and where that is changed. Free of routing: the page passes the
 * environment and the hrefs (AdminActionsPages.tsx), the tests a fake
 * AdminActionsService.
 */

import { ChevronRight, Lock } from "lucide-react";

import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useAdminActionsListing } from "@/hooks/admin-action-queries";

import { ActionPolicyTags, type AdminActionHrefs } from "./AdminActionBits";
import { groupByService, helpSummary, serviceName, whyNotText } from "./adminActionsModel";
import { AdminActionsError, AdminActionsOff, EnvironmentUnavailable, NoAdminActions } from "./AdminActionsStates";

export interface AdminEnv {
  /** The control-plane environment id. */
  id: string;
  name: string;
}

export function AdminActionsList({ env, hrefs }: { env: AdminEnv; hrefs: AdminActionHrefs }) {
  const listing = useAdminActionsListing(env.id);
  if (listing.isPending) {
    return (
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  }
  if (listing.isError) {
    return <AdminActionsError error={listing.error} subject="admin actions" onRetry={() => void listing.refetch()} retrying={listing.isFetching} />;
  }
  const { enabled, actions, unavailable, callerRoles } = listing.data;
  if (!enabled) return <AdminActionsOff env={env.name} />;
  if (actions.length === 0) return <NoAdminActions env={env.name} />;
  return (
    <div className="space-y-4" data-testid="admin-actions-list">
      <EnvironmentUnavailable reason={unavailable} env={env.name} />
      {callerRoles.length > 0 && (
        <p className="text-meta text-ink-muted" data-testid="admin-actions-caller-roles">
          Your roles in {env.name}: {callerRoles.join(", ")}
        </p>
      )}
      {groupByService(actions).map((group) => (
        <section key={group.service} aria-labelledby={`admin-svc-${group.service}`} data-testid={`admin-actions-group-${group.service}`}>
          <h2 id={`admin-svc-${group.service}`} className="mb-2 flex items-baseline gap-2 text-section text-ink">
            {serviceName(group.service)}
            <span className="font-mono text-meta font-normal text-ink-muted">{group.service}</span>
          </h2>
          <Card padding="none">
            <ul className="divide-y divide-border-subtle">
              {group.actions.map((action) => {
                const why = action.invocable ? "" : whyNotText(action.whyNot, env.name, action.roles);
                return (
                  <li key={action.procedure} data-testid={`admin-action-row-${action.method}`}>
                    <Link
                      href={hrefs.action(action.procedure)}
                      className="no-color group flex items-start gap-3 px-4 py-3 hover:bg-ink/5 focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      <span className="min-w-0 flex-1 space-y-1">
                        <span className="flex flex-wrap items-center gap-2">
                          <span className="text-ui font-medium text-ink group-hover:underline">{action.label}</span>
                          <ActionPolicyTags action={action} />
                        </span>
                        {action.help && <span className="block text-ui text-ink-muted">{helpSummary(action.help)}</span>}
                        {why && (
                          <span className="flex items-start gap-1.5 text-meta text-ink-muted" data-testid={`admin-action-why-not-${action.method}`}>
                            <Lock className="mt-0.5 h-3 w-3 shrink-0" aria-hidden="true" />
                            {why}
                          </span>
                        )}
                      </span>
                      <ChevronRight className="mt-0.5 h-4 w-4 shrink-0 text-ink-muted" aria-hidden="true" />
                    </Link>
                  </li>
                );
              })}
            </ul>
          </Card>
        </section>
      ))}
    </div>
  );
}
