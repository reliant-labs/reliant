// Copyright (c) 2025 Reliant Labs

/**
 * Settings › Members: who belongs to the active org, and the means to change it.
 *
 *   Members      the org's name (admins and owners rename it), the roster
 *                (role, change role, remove), the seat count, inviting, the
 *                pending invitations, and leaving
 *   Permissions  the grant editor (MemberPermissions): pick a person, set a
 *                level everywhere in the org, then extra access per app or
 *                environment; and who may use each of the org's AI keys open
 *                to selected people (AIAccountGrants; admins and owners)
 *
 * The tab, and the person Permissions shows, are in the URL
 * (`?tab=permissions&member=<user id>`), so they can be linked and survive a
 * reload.
 *   Activity     who created, invited, joined, left, was removed or changed
 *                role (admins and owners)
 *   Automations  the automations and saved workflows of people who left, to
 *                adopt, offer to a member, or fork (admins and owners;
 *                OrphanedAutomations). A member offered one sees it on the
 *                Members tab (TriggerOffers).
 *   Shared       the person's own shared projects and groups, with Share /
 *                Stop sharing (everyone); and, for admins and owners, what
 *                other members shared, each with Make private (SharedItems)
 *
 * Membership administration is gated on the caller's ROLE in the org (admin or
 * owner), never on a grant; only an owner touches owners. The controls a
 * member could not use are not offered, but the server is the control: every
 * refusal still arrives as a reason with its own words (members.ts).
 *
 * Keyed by org: a switch remounts the page, so nothing from the previous
 * org's roster can be shown or acted on in the next one.
 */

import { useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { UserPlus } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Tabs from "@/components/forge-ui/tabs";
import { useActiveOrg } from "@/hooks/useOrgs";
import type { MyOrg } from "@/services/controlPlane/orgs";
import { canAdministerMembers } from "@/services/controlPlane/members";
import { resolveMembersTab, type MembersTab, type SettingsTab } from "@/routeSchemas";

import { SettingsPageHeader } from "../../SettingsPageHeader";
import { MemberPermissions } from "../MemberPermissions";
import { AIAccountGrants } from "./AIAccountGrants";
import { InviteDialog } from "./InviteDialog";
import { MemberRoster } from "./MemberRoster";
import { MembershipActivity } from "./MembershipActivity";
import { OrphanedAutomations } from "./OrphanedAutomations";
import { PendingInvitations } from "./PendingInvitations";
import { LeaveOrganization } from "./LeaveOrganization";
import { OrganizationName } from "./OrganizationName";
import { useMembers } from "./useMembers";
import { SeatCount } from "./SeatCount";
import { SharedItems } from "./SharedItems";
import { TriggerOffers } from "./TriggerOffers";

export function MembersPage() {
  const { active, isLoading } = useActiveOrg();
  if (!active) {
    return (
      <div className="space-y-6">
        <SettingsPageHeader title="Members" description="The people in your organization, and what each of them may do." />
        <p className="text-sm text-muted-foreground" role="status">
          {isLoading ? "Loading your organization…" : "You're not in an organization yet."}
        </p>
      </div>
    );
  }
  return <OrgMembersPage key={active.id} org={active} />;
}

function OrgMembersPage({ org }: { org: MyOrg }) {
  const isAdmin = canAdministerMembers(org.role);
  // The tab and the person Permissions shows live in the URL, so a link
  // opens them and a reload keeps them.
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { tab?: SettingsTab; member?: string };
  const requested = resolveMembersTab(search.tab);
  const tab: MembersTab = isAdmin || requested === "members" || requested === "permissions" || requested === "shared" ? requested : "members";
  const setSearch = (next: { tab?: MembersTab; member?: string }) => {
    void navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...prev, ...next }),
      replace: true,
    });
  };
  const setTab = (next: MembersTab) => setSearch({ tab: next });
  const [inviteOpen, setInviteOpen] = useState(false);
  const members = useMembers(org.id);
  const seats = members.data?.pages[0]?.seats ?? null;
  const roster = members.data?.pages.flatMap((p) => p.members) ?? [];
  const joinedAt = Object.fromEntries(roster.map((m) => [m.userId, m.joinedAt]));

  const tabs = [
    { id: "members", label: "Members" },
    { id: "permissions", label: "Permissions" },
    // Third, so it is on screen on a phone.
    { id: "shared", label: "Shared" },
    ...(isAdmin
      ? [
          { id: "activity", label: "Activity" },
          { id: "automations", label: "Automations" },
        ]
      : []),
  ];

  return (
    <div className="forge-ui space-y-6" data-testid="members-page">
      <SettingsPageHeader
        title="Members"
        description={`The people in ${org.name}, and what each of them may do here.`}
        meta={seats && <SeatCount seats={seats} />}
        actions={
          isAdmin && (
            <Button variant="primary" leftIcon={<UserPlus className="h-4 w-4" aria-hidden="true" />} onClick={() => setInviteOpen(true)} data-testid="members-invite">
              Invite member
            </Button>
          )
        }
      />

      <Tabs tabs={tabs} activeTab={tab} onChange={(id) => setTab(id as MembersTab)} ariaLabel="Members sections" />

      {tab === "members" && (
        <div className="space-y-6">
          <OrganizationName org={org} />
          <TriggerOffers org={org} members={roster} />
          <MemberRoster org={org} query={members} />
          {isAdmin && <PendingInvitations org={org} />}
          <LeaveOrganization org={org} />
        </div>
      )}
      {tab === "permissions" && (
        <div className="space-y-6">
          <MemberPermissions
            embedded
            selectedUserId={search.member}
            onSelect={(member) => setSearch({ tab: "permissions", member })}
            onChangeRole={() => setTab("members")}
            joinedAt={joinedAt}
          />
          {isAdmin && <AIAccountGrants org={org} members={roster} />}
        </div>
      )}
      {tab === "activity" && isAdmin && <MembershipActivity org={org} members={roster} />}
      {tab === "automations" && isAdmin && <OrphanedAutomations org={org} members={roster} />}
      {tab === "shared" && <SharedItems org={org} />}

      {isAdmin && <InviteDialog open={inviteOpen} onClose={() => setInviteOpen(false)} org={org} seats={seats} />}
    </div>
  );
}
