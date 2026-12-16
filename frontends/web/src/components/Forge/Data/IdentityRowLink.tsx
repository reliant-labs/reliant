// Copyright (c) 2025 Reliant Labs

import { useContext } from "react";
import Link from "@/components/forge-ui/link";
import { isMergedEnvId, useAppSet } from "@/hooks/appSet";
import { useIdentityOrg, useIdentityStatus } from "@/hooks/identity-queries";
import { ForgeConsoleContext } from "../Console/consoleContext";
import { identityDataLinksEnabled, type IdentityTarget } from "./identityLinks-model";

/**
 * "Open in Users" for a row's identity subject. Over a set of apps
 * (hooks/appSet.tsx) several members' sign-in services can each hold a user
 * with this id, so a user link also names the row's own member environment
 * (`userEnv`, EnvPage/IdentityUsers.tsx): `env.id` here is the member's, the
 * database the row was read from, never the set's merged id.
 */
export function IdentityRowLink({ env, target }: { env: { id: string; name: string }; target: IdentityTarget }) {
  const console = useContext(ForgeConsoleContext);
  const set = useAppSet();
  const userEnv = set && "user" in target && !isMergedEnvId(env.id) ? { userEnv: env.id } : {};
  return console && identityDataLinksEnabled() ? <AvailableIdentityLink env={env} target={target} href={(search) => console.href({ kind: "users" }, { env: env.name, ...search, ...userEnv })} /> : null;
}
function AvailableIdentityLink({ env, target, href }: { env: { id: string; name: string }; target: IdentityTarget; href: (target: IdentityTarget) => string }) {
  const org = useIdentityOrg();
  const status = useIdentityStatus(org.orgId, env.id);
  // Status is scoped to the actual environment, not its identity's owner or a
  // previously selected environment. Errors/refusals never produce a link.
  if (status.error || !status.data?.hasInstance) return null;
  return <Link href={href(target)} className="inline-flex text-xs text-primary-ink hover:underline" data-testid="data-open-identity">Open in Users</Link>;
}
