// Copyright (c) 2025 Reliant Labs

/**
 * /forge/p/:project/users — who can sign in to an environment, as a console
 * page.
 *
 * A page beside Data and Storage, not only an environment tab, for the reason
 * those give: what an environment HAS is a project page scoped by the top
 * bar's environment control, the console's one environment selector. "Who
 * are my users?" was otherwise three clicks deep (Environments › prod ›
 * Identity), where nobody looked for it.
 *
 * The content is the environment page's Identity tab (EnvPage/IdentityTab.tsx)
 * in its page layout: the people first — search, state, roles, the verbs —
 * and the sign-in service that holds them (its state, issuer and
 * applications) beside them. The tab stays, and links here; `?tab=identity`
 * links keep opening it. This page reads `user` and `q` the way the tab does,
 * so "Open in Users" from a Data row opens the same person.
 *
 * Above it all is the USER ACTIVITY slot: new, returning and active people
 * over time, which another workstream fills (UserActivitySlot below).
 */

import { useMemo, type ReactNode } from "react";
import { Layers, Users } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";

import { appOfEnvId, isMergedEnvId, useAppSet, type AppSetValue } from "@/hooks/appSet";
import { useIdentityOrg, useIdentityStatuses } from "@/hooks/identity-queries";
import type { IdentityStatus } from "@/services/controlPlane/identity/api";
import type { LiveEnv } from "@/services/forge/live";
import type { EnvLifecycle } from "@/services/forge/roster";

import { MemberConsole } from "../Console/consoleAppSet";
import { useForgeConsole } from "../Console/consoleContext";
import { ENV_ALL } from "../Console/envScope";
import { Frame, IdentityTab, MergedIdentity, type IdentityLayout } from "../EnvPage/IdentityTab";
import { CloudNotice } from "../SourceNotices";

function PageFrame({ children }: { children: ReactNode }) {
  return (
    <div className="min-w-0 space-y-4" data-testid="console-users">
      <PageHeader
        density="compact"
        title="Users"
        subtitle="Who can sign in to this environment's apps, through the sign-in service Reliant runs for it."
        className="mb-0"
      />
      {children}
    </div>
  );
}

/**
 * ── USER ACTIVITY SLOT ──────────────────────────────────────────────────────
 * Reserved for user activity — new, returning and active people in the scoped
 * environment — which another workstream is building. It renders nothing
 * until then. Fill it here, not elsewhere on the page: it is the first thing
 * under the header, above the list, for one environment at a time.
 */
function UserActivitySlot(_props: { env: string; environmentId: string | null }) {
  return null;
}

export function UsersPage() {
  return (
    <PageFrame>
      <ScopedIdentity layout="page" />
    </PageFrame>
  );
}

/**
 * The scoped environment's identity, in `layout`, with the states the scope
 * can be in (loading, every environment, an unknown name). The Users page and
 * the Auth page's tabs (AuthPage.tsx, U6d) both draw it.
 */
export function ScopedIdentity({ layout }: { layout: IdentityLayout }) {
  const { env, roster, setEnv, href } = useForgeConsole();
  const set = useAppSet();

  if (roster.isLoading || roster.resolvingName) {
    return (
      <>
        <Card padding="none" aria-label="Loading" aria-busy="true">
          <SkeletonLoader variant="table-row" count={4} />
        </Card>
      </>
    );
  }

  const availability = roster.live.data?.availability;

  if (env === ENV_ALL) {
    const choices = roster.envs.filter((candidate) => !!candidate.live || candidate.lifecycle === "local");
    return (
      <>
        <CloudNotice availability={availability} detail={roster.live.data?.detail} />
        <Frame icon={<Layers className="h-4 w-4" />} title="Choose an environment" testId="users-choose-env">
          <p>Each environment signs people in on its own, with users of its own. Pick one here or in the top bar; every link you share keeps it.</p>
          {choices.length > 0 && (
            <div className="flex flex-wrap gap-2 pt-1">
              {choices.map((candidate) => (
                <Button
                  key={candidate.name}
                  variant="outline"
                  size="sm"
                  className="min-h-[44px] min-w-[44px] sm:min-h-0 sm:min-w-0"
                  onClick={() => setEnv(candidate.name)}
                  data-testid={`users-env-${candidate.name}`}
                >
                  {candidate.name}
                </Button>
              ))}
            </div>
          )}
        </Frame>
      </>
    );
  }

  const scoped = roster.envs.find((candidate) => candidate.name === env) ?? null;
  if (!scoped) {
    return (
      <>
        <CloudNotice availability={availability} detail={roster.live.data?.detail} />
        <Frame icon={<Users className="h-4 w-4" />} title={`There is no environment named ${env}`} testId="users-env-unknown">
          <p>
            This project has no environment by that name.{" "}
            <Link href={href({ kind: "environments" })} className="font-medium text-ink underline-offset-2 hover:underline">
              See its environments
            </Link>
            .
          </p>
        </Frame>
      </>
    );
  }

  if (set && scoped.live && isMergedEnvId(scoped.live.id)) {
    return (
      <>
        <CloudNotice availability={availability} detail={roster.live.data?.detail} />
        <SetIdentity set={set} envId={scoped.live.id} envName={scoped.name} lifecycle={scoped.lifecycle} layout={layout} />
      </>
    );
  }

  return (
    <>
      {layout !== "service" && <UserActivitySlot env={scoped.name} environmentId={scoped.live?.id ?? null} />}
      <CloudNotice availability={availability} detail={roster.live.data?.detail} />
      <IdentityTab
        key={scoped.live?.id ?? scoped.name}
        envName={scoped.name}
        lifecycle={scoped.lifecycle}
        live={scoped.live}
        liveLoading={roster.live.isLoading}
        layout={layout}
      />
    </>
  );
}

/** How far a member environment's identity is along, for the one shown when none runs yet: lower is further. */
function identityRank(status: IdentityStatus | undefined): number {
  if (!status) return 5;
  if (status.hasInstance) return 0;
  if (status.refused) return 1;
  if (status.notEnabledReason === "pending") return 2;
  if (status.notEnabledReason === "no-shape") return 3;
  return 4;
}

/**
 * A set's environment's sign-in (hooks/appSet.tsx). One sign-in service
 * among its members (or one they share): that member's own page, in its
 * console, so every verb acts on it. Several: one page over them all, the
 * people as one list (MergedIdentity). With none running, the member
 * furthest along says where it stands (declared, pending, refused).
 */
function SetIdentity({ set, envId, envName, lifecycle, layout }: { set: AppSetValue; envId: string; envName: string; lifecycle: EnvLifecycle; layout: IdentityLayout }) {
  const { forgeProject } = useForgeConsole();
  const org = useIdentityOrg();
  const members = useMemo(() => set.membersOfEnv.get(envId) ?? [], [set, envId]);
  const statuses = useIdentityStatuses(org.orgId, members.map((member) => member.id));
  if (org.isLoading || statuses.some((status) => status.isLoading)) {
    return (
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  }
  const running = new Map<string, { member: LiveEnv; status: IdentityStatus }>();
  members.forEach((member, index) => {
    const status = statuses[index]?.data;
    if (!status?.hasInstance) return;
    const instance = status.ownerEnvironmentId || member.id;
    // The instance's own environment speaks for it when it is in the set; else its first sharer here.
    if (!running.has(instance) || member.id === instance) running.set(instance, { member, status });
  });
  if (running.size > 1) {
    // Several sign-in services: one page over them all (EnvPage/IdentityTab.tsx MergedIdentity).
    const instances = [...running.values()].map(({ member, status }) => ({ envId: member.id, app: appOfEnvId(set, member.id) ?? member.project, status }));
    return <MergedIdentity instances={instances} envName={envName} layout={layout} />;
  }
  const shown =
    running.size > 0
      ? [...running.values()].map(({ member }) => member)
      : [
          members.reduce<LiveEnv | null>((best, member, index) => {
            if (!best) return member;
            const rank = identityRank(statuses[index]?.data);
            const bestRank = identityRank(statuses[members.indexOf(best)]?.data);
            return rank < bestRank || (rank === bestRank && member.project === forgeProject) ? member : best;
          }, null),
        ].filter((member): member is LiveEnv => !!member);
  return (
    <>
      {shown.map((member) => {
        const app = appOfEnvId(set, member.id) ?? member.project;
        return (
          <MemberConsole key={member.id} app={app}>
            {layout !== "service" && <UserActivitySlot env={envName} environmentId={member.id} />}
            <IdentityTab envName={envName} lifecycle={lifecycle} live={member} liveLoading={false} layout={layout} />
          </MemberConsole>
        );
      })}
    </>
  );
}
