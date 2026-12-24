/**
 * One member's permissions: everywhere in the org, then the apps and
 * environments where they hold more, then (on request) every scope.
 */

import { AlertTriangle, Loader2 } from "lucide-react";

import Button from "@/components/forge-ui/button";
import {
  isPresetRole,
  isSensitive,
  missingFromRole,
  roleName,
  shortLabel,
} from "@/services/controlPlane/orgPermissions";

import { EnvironmentAccess } from "./EnvironmentAccess";
import { IndividualPermissions } from "./IndividualPermissions";
import { OrgWideCard } from "./OrgWideCard";
import { SensitiveTag } from "./PermissionCheckbox";
import type { MemberPanelProps } from "./shared";

// What `forge cloud login` and the credential helper ask for (forge
// internal/cloud LoginScopes). A token that resolves to nothing org-wide is
// refused when it is minted (orggrants.CarriesNothingOrgWide), so someone
// whose permissions are ALL environment-bound needs one of these org-wide to
// use them from forge; the console needs none.
const FORGE_LOGIN_SCOPES = ["deploy:read", "deploy:write", "secret:read", "secret:write", "domain:read", "domain:write"];
// The read the hint offers: the narrowest grant that unblocks the mint.
const HINT_READ = "deploy:read";

/**
 * The environment-only trap: every grant bound to an environment and nothing
 * org-wide that forge's login asks for. The console honours such grants, but
 * a token for them is refused at the mint.
 */
function needsOrgWideRead(p: Pick<MemberPanelProps, "member">): boolean {
  if (isPresetRole(p.member)) return false;
  const hasBound = p.member.environmentGrants.some((g) => g.scopes.length > 0);
  return hasBound && !p.member.scopes.some((s) => FORGE_LOGIN_SCOPES.includes(s));
}

export function MemberDetail(
  props: MemberPanelProps & {
    saving: boolean;
    joinedAt?: Date | null;
    /** Opens the Members tab, where a role is changed. */
    onChangeRole?: () => void;
  },
) {
  const { member, grantable, locked, saving, joinedAt, onChangeRole, onSave } = props;
  const hint = needsOrgWideRead(props);
  const canFix = hint && locked === null && grantable.includes(HINT_READ);

  return (
    <div className="min-w-0 space-y-5 p-4 md:p-5" data-testid={`permissions-member-${member.userId}`}>
      <header>
        <h3 className="flex items-center gap-2 text-section text-foreground">
          <span className="truncate" title={member.email}>
            {member.email}
          </span>
          {saving && <Loader2 className="h-4 w-4 shrink-0 animate-spin text-muted-foreground" aria-label="Saving" />}
        </h3>
        <p className="text-sm text-muted-foreground">
          {roleName(member.role)}
          {joinedAt ? ` · member since ${joinedAt.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" })}` : ""}
        </p>
      </header>

      {hint && (
        <div className="space-y-2 rounded-md border border-border/60 bg-background p-3" data-testid={`permissions-hint-${member.userId}`}>
          <p className="flex gap-1.5 text-sm text-warning-ink">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              These work in the console. To use them from forge or the CLI, {member.email} also needs one permission
              held org-wide; <span className="font-mono">{HINT_READ}</span> is enough. A token that could act only inside one
              environment is refused when it is minted.
            </span>
          </p>
          {canFix && (
            <Button
              variant="outline"
              size="xs"
              onClick={() => onSave({ scopes: [...member.scopes, HINT_READ], environmentGrants: member.environmentGrants })}
            >
              Grant {HINT_READ} org-wide
            </Button>
          )}
        </div>
      )}

      {isPresetRole(member) ? <RoleCard {...props} onChangeRole={onChangeRole} /> : <OrgWideCard {...props} />}
      <EnvironmentAccess {...props} />
      <IndividualPermissions {...props} />
    </div>
  );
}

/**
 * An owner or admin: their org-wide set follows the role, changed on the
 * Members tab, so it is shown and not edited here. It says what the role's
 * set is actually missing rather than claiming every permission.
 */
function RoleCard({ member, onChangeRole }: MemberPanelProps & { onChangeRole?: () => void }) {
  const role = roleName(member.role);
  const missing = missingFromRole(member);
  return (
    <section className="rounded-xl border border-border/60 bg-background p-4" data-testid="permissions-role-card">
      <h4 className="text-ui font-semibold text-foreground">Everywhere in the org</h4>
      <p className="text-sm text-muted-foreground">
        {role}: permissions follow the role.{" "}
        {onChangeRole ? (
          <button type="button" onClick={onChangeRole} className="text-primary-ink underline-offset-2 hover:underline">
            Change the role on the Members tab
          </button>
        ) : (
          "Change the role on the Members tab"
        )}{" "}
        to narrow it.
      </p>
      {missing.length === 0 ? (
        <p className="mt-2 text-sm text-foreground">Holds every org permission.</p>
      ) : (
        <div className="mt-2" data-testid="permissions-role-missing">
          <p className="flex items-center gap-1.5 text-sm text-warning-ink">
            <AlertTriangle className="h-4 w-4 shrink-0" aria-hidden="true" />
            Missing {missing.length} of the role&apos;s permissions:
          </p>
          <ul className="mt-1 flex flex-wrap gap-x-3 gap-y-1">
            {missing.map((s) => (
              <li key={s} className="inline-flex items-center gap-1 text-sm text-foreground">
                {shortLabel(s)} <span className="font-mono text-xs text-muted-foreground">{s}</span>
                {isSensitive(s) && <SensitiveTag />}
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}
