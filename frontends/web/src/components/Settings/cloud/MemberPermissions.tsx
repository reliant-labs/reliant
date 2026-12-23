/**
 * WHO IN THE ORG MAY DO WHAT, AND WHERE.
 *
 * A grant is per (org, user, permission), and it is the whole of a person's
 * authority: no check consults a role. A grant is held either ORG-WIDE or on
 * ONE ENVIRONMENT (control-plane docs/design/orgs-and-members.md §4), and what
 * someone may do on an environment is the union of the two.
 *
 * The page is person first: the members on the left (each with their role and
 * a one-line summary), the selected one on the right, in three parts:
 *
 *   Everywhere in the org   one LEVEL (orgPermissions.ts: a named set of
 *                           org-wide scopes the page recognises; the server
 *                           stores scopes only) and what they hold beyond it
 *   Extra access by app     the environments where they hold more, named by
 *                           app, since four apps each have a `dev`
 *   Individual permissions  every scope as its own box, on request
 *
 * The selection is the caller's to keep (MembersPage puts it in the URL, so
 * it can be linked and survives a reload); without one it is local state.
 *
 * ── THE SET IS COMPLETE, NOT A DELTA ──────────────────────────────────
 *
 * Every edit sends the member's whole new set, org-wide AND every
 * environment's, in one UpdateOrgMemberGrants. That makes the call idempotent,
 * and it means two admins editing the same person cannot interleave into a
 * combination neither of them chose. It is also why a change has to send the
 * permissions that are STAYING (a scope this page does not know among them),
 * and why `environment_grants` is sent even when empty: leaving it out is how
 * an old client says "leave the environments alone".
 *
 * ── WHY DISABLE RATHER THAN LET IT FAIL ───────────────────────────────
 *
 * The server refuses a permission the caller does not hold — org-wide, or on
 * that environment — always. Disabling those controls is not the control; it
 * is what stops the UI offering an edit it already knows will be refused, and
 * the tooltip says which rule refused it.
 *
 * ── OPTIMISM, AND WHY IT IS REVERTED ON FAILURE ───────────────────────
 *
 * A change shows immediately because a permissions screen with a spinner per
 * click is unusable. But a failed edit REVERTS it: a box left ticked after
 * the server refused is the worst outcome available here, because the operator
 * walks away believing someone has authority they do not have.
 */

import { useCallback, useEffect, useRef, useState } from "react";
import { Check, Copy, Loader2 } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { cn } from "@/lib/utils";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import {
  editOutcome,
  listMemberPermissions,
  memberPermissionErrorMessage,
  updateMemberPermissions,
  type GrantEnvironment,
  type MemberPermissions as Member,
} from "@/services/controlPlane/memberPermissions";
import { byDisplayOrder, isPresetRole, memberSummary } from "@/services/controlPlane/orgPermissions";
import { SettingsPageHeader } from "../SettingsPageHeader";
import { MemberDetail } from "./permissions/MemberDetail";
import type { Edit } from "./permissions/shared";

// Holding this is what makes someone a permission administrator.
const ADMIN_PERMISSION = "token:write";

export interface MemberPermissionsProps {
  /**
   * Rendered as the Permissions tab of the Members page
   * (members/MembersPage.tsx), which owns the page heading.
   */
  embedded?: boolean;
  /** The member shown, when the caller keeps it (the URL). */
  selectedUserId?: string;
  onSelect?: (userId: string) => void;
  /** Opens the Members tab, where a role is changed. */
  onChangeRole?: () => void;
  /** When each member joined, by user id (the roster's). */
  joinedAt?: Readonly<Record<string, Date | null>>;
}

export function MemberPermissions(props: MemberPermissionsProps = {}) {
  const orgId = useActiveOrgStore((s) => s.effectiveId);
  // Separate lifetimes also protect A → B → A: A's first request must not
  // overwrite a newer roster merely because the selected id matches again.
  return <OrgMemberPermissions key={orgId ?? ""} orgId={orgId} {...props} />;
}

/** What the page says about one member whose permissions it may be wrong about. */
interface Notice {
  email: string;
  text: string;
  /** Still unknown: the warning stays, with a way to read again. */
  unsettled: boolean;
}

function sameSet(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((s) => b.includes(s));
}

/** Whether two complete sets grant the same, in any order. */
function sameEdit(a: Edit, b: Edit): boolean {
  const bound = (e: Edit) => e.environmentGrants.filter((g) => g.scopes.length > 0);
  const ab = bound(a);
  const bb = bound(b);
  return (
    sameSet(a.scopes, b.scopes) &&
    ab.length === bb.length &&
    ab.every((g) => {
      const other = bb.find((h) => h.environmentId === g.environmentId);
      return other !== undefined && sameSet(g.scopes, other.scopes);
    })
  );
}

/** Whom to show with nothing chosen: the first member whose grants this page edits. */
function defaultMember(members: Member[]): Member | undefined {
  return members.find((m) => !isPresetRole(m)) ?? members[0];
}

function OrgMemberPermissions({
  orgId,
  embedded = false,
  selectedUserId,
  onSelect,
  onChangeRole,
  joinedAt,
}: MemberPermissionsProps & { orgId: string | null }) {
  const live = useRef(true);
  const isCurrent = useCallback(() => live.current && useActiveOrgStore.getState().effectiveId === orgId, [orgId]);
  useEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const [members, setMembers] = useState<Member[]>([]);
  const [grantable, setGrantable] = useState<string[]>([]);
  const [environments, setEnvironments] = useState<GrantEnvironment[]>([]);
  const [environmentScopes, setEnvironmentScopes] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [copyState, setCopyState] = useState<"idle" | "copied" | "failed">("idle");
  const [localSelected, setLocalSelected] = useState<string | undefined>(undefined);

  const copyOrganizationId = async () => {
    if (!orgId) return;
    try {
      await navigator.clipboard.writeText(orgId);
      if (isCurrent()) setCopyState("copied");
    } catch {
      if (isCurrent()) setCopyState("failed");
    }
  };
  const [saving, setSaving] = useState<Record<string, number>>({});

  const fetchMembers = useCallback(async () => {
    try {
      setError(null);
      if (!orgId) return;
      const res = await listMemberPermissions(orgId);
      if (!isCurrent()) return;
      setMembers(res.members);
      setGrantable(res.grantable);
      setEnvironments(res.environments);
      setEnvironmentScopes(byDisplayOrder(res.environmentScopes));
    } catch (err) {
      if (!isCurrent()) return;
      console.error("Failed to load member permissions:", err);
      setError("Could not load member permissions.");
    } finally {
      if (isCurrent()) setLoading(false);
    }
  }, [isCurrent, orgId]);

  useEffect(() => {
    setMembers([]);
    setGrantable([]);
    setEnvironments([]);
    setEnvironmentScopes([]);
    setLoading(true);
    void fetchMembers();
  }, [fetchMembers]);

  const canAdminister = grantable.includes(ADMIN_PERMISSION);

  const operations = useRef(new Map<string, number>());
  // What the server last confirmed for each member: the list's set, or a
  // successful update's answer. A refusal goes back here, never to what was
  // rendered before the edit: with two quick edits, the second one's "before"
  // holds the first one's optimistic change, which the server may refuse too.
  const confirmed = useRef(new Map<string, Edit>());
  // Per member, the updates in flight together and how many were accepted.
  const inFlight = useRef(new Map<string, { count: number; accepted: number }>());
  // An ambiguous burst stays unresolved until an authoritative read completes,
  // even if another edit starts (and is refused) while that read is pending.
  const unresolved = useRef(new Set<string>());
  // Members unresolved because an edit's answer was lost (editOutcome), and
  // the last complete set sent for each: what a re-read is compared with.
  const lostAnswer = useRef(new Set<string>());
  const attempted = useRef(new Map<string, Edit>());
  // Per member, unlike `error`: an edit to someone else never clears it, and
  // an unsettled one stays until a re-read succeeds.
  const [notices, setNotices] = useState<Record<string, Notice>>({});
  const notify = (userId: string, notice: Notice | null) =>
    setNotices((current) => {
      const next = { ...current };
      if (notice) next[userId] = notice;
      else delete next[userId];
      return next;
    });
  const applyTo = (userId: string, edit: Edit) =>
    setMembers((current) => current.map((m) => (m.userId === userId ? { ...m, ...edit } : m)));

  // Read what the server holds for one unresolved member and show it. A newer
  // edit invalidates the read, and arranges its own when it settles.
  const reread = async ({ userId, email }: Pick<Member, "userId" | "email">) => {
    if (!orgId) return;
    const asOf = operations.current.get(userId);
    try {
      const res = await listMemberPermissions(orgId);
      if (!isCurrent() || operations.current.get(userId) !== asOf) return;
      const lost = lostAnswer.current.has(userId);
      unresolved.current.delete(userId);
      lostAnswer.current.delete(userId);
      const fresh = res.members.find((m) => m.userId === userId);
      if (!fresh) {
        confirmed.current.delete(userId);
        setMembers((current) => current.filter((m) => m.userId !== userId));
        notify(userId, { email, unsettled: false, text: `${email} is no longer in this organization, so their permissions are not shown.` });
        return;
      }
      const held: Edit = { scopes: fresh.scopes, environmentGrants: fresh.environmentGrants };
      confirmed.current.set(userId, held);
      applyTo(userId, held);
      if (!lost) {
        notify(userId, null);
        return;
      }
      const sent = attempted.current.get(userId);
      const saved = sent !== undefined && sameEdit(sent, held);
      notify(userId, {
        email,
        unsettled: false,
        text: `The answer to your change to ${email}'s permissions was lost. Reading them again shows ${saved ? "your change was saved" : "your change was not saved"}; what is shown is what they hold now.`,
      });
    } catch (err) {
      if (!isCurrent() || operations.current.get(userId) !== asOf) return;
      console.error("Failed to re-read member permissions:", err);
      notify(userId, {
        email,
        unsettled: true,
        text: lostAnswer.current.has(userId)
          ? `The answer to your change to ${email}'s permissions was lost, and reading them again failed, so what is shown may not be what they hold.`
          : `Could not confirm what ${email} now holds: reading their permissions again failed, so what is shown may not be what they hold.`,
      });
    }
  };

  const save = async (member: Member, next: Edit) => {
    if (!orgId || !isCurrent()) return;
    const operation = (operations.current.get(member.userId) ?? 0) + 1;
    operations.current.set(member.userId, operation);
    const isLatest = () => isCurrent() && operations.current.get(member.userId) === operation;
    const burst = inFlight.current.get(member.userId) ?? { count: 0, accepted: 0 };
    inFlight.current.set(member.userId, burst);
    burst.count += 1;
    // With nothing else in flight or awaiting reconciliation, what is
    // rendered is the list's set, or what the last edits settled on.
    if (burst.count === 1 && !unresolved.current.has(member.userId)) {
      confirmed.current.set(member.userId, { scopes: member.scopes, environmentGrants: member.environmentGrants });
    }
    const lastConfirmed = () => confirmed.current.get(member.userId)!;
    const apply = (edit: Edit) => applyTo(member.userId, edit);
    const bump = (by: number) =>
      setSaving((s) => ({ ...s, [member.userId]: Math.max(0, (s[member.userId] ?? 0) + by) }));
    // Once nothing is in flight for this member, show what the server holds.
    // Two overlapping updates both accepted: whichever the server applied last
    // is what it holds, and the order the answers arrived in does not say
    // which. A lost answer says nothing either. Read it rather than guess.
    const settle = () => {
      burst.count -= 1;
      if (burst.count > 0) return;
      inFlight.current.delete(member.userId);
      if (burst.accepted > 1 || unresolved.current.has(member.userId)) {
        unresolved.current.add(member.userId);
        void reread(member);
        return;
      }
      apply(lastConfirmed());
    };

    // Only the environments the server lists are sent. A grant on one it no
    // longer lists (deleted) is inert, and naming it would be refused as an
    // environment outside the org.
    const known = new Set(environments.map((e) => e.id));
    const environmentGrants = next.environmentGrants.filter((g) => known.has(g.environmentId));

    // Optimistic, then reverted below if the server refuses.
    apply({ scopes: next.scopes, environmentGrants });
    attempted.current.set(member.userId, { scopes: next.scopes, environmentGrants });
    setError(null);
    // A settled notice about this member is answered by this edit; an
    // unsettled one stays until a re-read succeeds.
    if (!unresolved.current.has(member.userId)) notify(member.userId, null);
    bump(1);
    try {
      const updated = await updateMemberPermissions(member.userId, next.scopes, orgId, environmentGrants);
      if (!isCurrent()) return;
      const answer: Edit = { scopes: updated.scopes, environmentGrants: updated.environmentGrants };
      // Kept even when a later edit superseded this one: if that edit is
      // refused, this is what the server holds.
      confirmed.current.set(member.userId, answer);
      burst.accepted += 1;
      if (isLatest()) apply(answer);
    } catch (err) {
      if (!isCurrent()) return;
      if (editOutcome(err) === "unknown") {
        // The server may have applied it and lost only the answer, so the
        // confirmed set is no longer known: neither revert to it nor say
        // nothing changed. settle() reads what the server holds.
        console.error("Lost the answer to a member permissions update:", err);
        unresolved.current.add(member.userId);
        lostAnswer.current.add(member.userId);
        notify(member.userId, {
          email: member.email,
          unsettled: true,
          text: `The answer to your change to ${member.email}'s permissions was lost, so it is not known whether it was saved. Reading them again…`,
        });
        return;
      }
      if (!isLatest()) return;
      console.error("Failed to update member permissions:", err);
      apply(lastConfirmed());
      setError(memberPermissionErrorMessage(err, member.email));
    } finally {
      if (isCurrent()) {
        bump(-1);
        settle();
      }
    }
  };

  // Why nothing of a member's can be changed, or null when it can. The first
  // reason that applies wins, so the tooltip names the rule the operator can
  // act on.
  const lockedReason = (member: Member): string | null => {
    if (!canAdminister) return "Changing permissions needs token:write, which you don't hold.";
    if (isPresetRole(member)) {
      return `${member.role === "owner" ? "Owners'" : "Admins'"} permissions follow their role. Change their role on the Members tab to narrow it.`;
    }
    return null;
  };

  const chosenId = selectedUserId ?? localSelected;
  const selected = members.find((m) => m.userId === chosenId) ?? defaultMember(members);
  const select = (userId: string) => {
    setLocalSelected(userId);
    onSelect?.(userId);
  };

  return (
    <div className="space-y-6">
      {embedded ? (
        <p className="text-sm text-muted-foreground">
          Pick a person. Set what they can do everywhere in the organization, then add access for one app or environment. Changing someone&apos;s role resets these to that role&apos;s set. A token acting on someone&apos;s behalf can never carry more than that person holds.
        </p>
      ) : (
        <SettingsPageHeader
          title="Members"
          description="Control what each member of your organization is allowed to do, across the organization or on one environment. A token acting on someone's behalf can never carry more permissions than that person holds."
        />
      )}

      {orgId && (
        <div className="space-y-2">
          <p className="text-sm font-medium">Organization ID</p>
          <div className="flex flex-wrap items-center gap-2">
            <code className="select-all break-all text-sm text-muted-foreground">{orgId}</code>
            <Button
              variant="outline"
              size="sm"
              onClick={copyOrganizationId}
              aria-label="Copy organization ID"
              leftIcon={copyState === "copied" ? <Check /> : <Copy />}
            >
              {copyState === "copied" ? "Copied" : "Copy ID"}
            </Button>
          </div>
          <p className="text-xs text-muted-foreground">
            Use this ID with <code>forge env deploy &lt;env&gt; --org &lt;id&gt;</code> to select this organization for a new app.
          </p>
          {copyState === "failed" && (
            <p role="status" className="text-xs text-destructive-ink">
              Could not copy the organization ID. Select the ID above to copy it manually.
            </p>
          )}
        </div>
      )}

      {error && (
        <div role="alert" className="rounded-lg border border-destructive/40 bg-destructive/10 p-3">
          <p className="text-sm text-destructive-ink">{error}</p>
        </div>
      )}

      {Object.entries(notices).map(([userId, notice]) => (
        <div
          key={userId}
          role={notice.unsettled ? "alert" : "status"}
          data-testid={`permissions-notice-${userId}`}
          className="flex flex-wrap items-center gap-3 rounded-lg border border-warning/40 bg-warning/10 p-3"
        >
          <p className="min-w-0 flex-1 text-sm text-warning-ink">{notice.text}</p>
          {notice.unsettled && (
            <Button
              variant="outline"
              size="xs"
              aria-label={`Check ${notice.email} again`}
              disabled={(saving[userId] ?? 0) > 0}
              onClick={() => void reread({ userId, email: notice.email })}
            >
              Check again
            </Button>
          )}
        </div>
      ))}

      {!loading && !canAdminister && (
        <p className="text-xs text-muted-foreground">
          You can only view these. An organization admin with the{" "}
          <span className="font-mono">token:write</span> permission can change
          them.
        </p>
      )}

      <div className="rounded-xl border border-border bg-card" data-testid="permissions-panes">
        {loading ? (
          <div className="flex items-center gap-2 p-6 text-sm text-muted-foreground">
            <Loader2 className="w-4 h-4 animate-spin" />
            Loading members...
          </div>
        ) : members.length === 0 ? (
          <p className="p-6 text-sm text-muted-foreground">No members.</p>
        ) : (
          <div className="grid md:grid-cols-[minmax(12rem,15rem)_minmax(0,1fr)]">
            <nav aria-label="Members" className="border-b border-border md:border-b-0 md:border-r">
              <ul className="max-h-72 overflow-y-auto md:max-h-none">
                {members.map((member) => {
                  const current = member.userId === selected?.userId;
                  return (
                    <li key={member.userId} className="border-b border-border-subtle last:border-b-0">
                      <button
                        type="button"
                        aria-current={current ? "true" : undefined}
                        onClick={() => select(member.userId)}
                        data-testid={`permissions-row-${member.userId}`}
                        className={cn(
                          "relative flex w-full flex-col items-start gap-0.5 px-4 py-3 text-left hover:bg-foreground/5",
                          current && "bg-foreground/5"
                        )}
                      >
                        {current && <span aria-hidden="true" className="absolute inset-y-0 left-0 w-0.5 bg-primary" />}
                        <span className="flex w-full items-center gap-2">
                          <span className="truncate text-sm font-medium text-foreground" title={member.email}>
                            {member.email}
                          </span>
                          {(saving[member.userId] ?? 0) > 0 && (
                            <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-muted-foreground" aria-label="Saving" />
                          )}
                        </span>
                        <span className="text-xs text-muted-foreground">{memberSummary(member, environments)}</span>
                      </button>
                    </li>
                  );
                })}
              </ul>
            </nav>
            {selected && (
              <MemberDetail
                // A new person starts with nothing pending and nothing open.
                key={selected.userId}
                member={selected}
                environments={environments}
                environmentScopes={environmentScopes}
                grantable={grantable}
                locked={lockedReason(selected)}
                saving={(saving[selected.userId] ?? 0) > 0}
                joinedAt={joinedAt?.[selected.userId]}
                onChangeRole={onChangeRole}
                onSave={(edit) => void save(selected, edit)}
              />
            )}
          </div>
        )}
      </div>
    </div>
  );
}
