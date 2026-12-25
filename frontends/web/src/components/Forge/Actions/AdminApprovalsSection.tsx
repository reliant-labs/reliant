// Copyright (c) 2026 Reliant Labs

/**
 * An environment's admin action runs waiting for approval, at the top of its
 * Admin actions page: each one (a batch as one) with its decision card
 * (AdminActionApproval.tsx). Nothing is shown when nothing waits, or when the
 * runs cannot be read: the actions below still say what they need.
 *
 * A decided card leaves the list as the read refreshes (the decision
 * invalidates every AdminActionsService read); what came of it stays as one
 * line above the list, so the outcome is not lost with the card.
 */

import { useState } from "react";

import { usePendingAdminRuns } from "@/hooks/admin-action-queries";
import { useAuthIdentity } from "@/lib/auth/use-auth";

import { AdminActionApproval } from "./AdminActionApproval";
import type { AdminEnv } from "./AdminActionsList";
import { pendingApprovals, type AdminViewer } from "./adminApprovalModel";

export function AdminApprovalsSection({ env, viewer: viewerOverride }: { env: AdminEnv; viewer?: AdminViewer }) {
  const identity = useAuthIdentity();
  const viewer: AdminViewer = viewerOverride ?? { id: identity?.id ?? null, email: identity?.email ?? null };
  const pending = usePendingAdminRuns(env.id);
  const [outcomes, setOutcomes] = useState<{ key: string; text: string }[]>([]);
  const [left, setLeft] = useState<ReadonlySet<string>>(new Set());
  const items = pending.data ? pendingApprovals(pending.data.runs).filter((item) => !left.has(item.key)) : [];
  if (items.length === 0 && outcomes.length === 0) return null;
  return (
    <section className="space-y-2" aria-labelledby="admin-approvals-heading" data-testid="admin-approvals">
      <h3 id="admin-approvals-heading" className="text-section text-ink">
        Waiting for approval
      </h3>
      {outcomes.length > 0 && (
        <ul className="space-y-0.5" role="status" data-testid="admin-approvals-outcomes">
          {outcomes.map((outcome) => (
            <li key={outcome.key} className="text-ui text-ink">
              {outcome.text}
            </li>
          ))}
        </ul>
      )}
      {items.map((item) => (
        <AdminActionApproval
          key={item.key}
          item={item}
          env={env.name}
          viewer={viewer}
          onDone={(text) => {
            setOutcomes((current) => [{ key: `${item.key}-${current.length}`, text }, ...current].slice(0, 5));
            setLeft((current) => new Set(current).add(item.key));
          }}
        />
      ))}
    </section>
  );
}
