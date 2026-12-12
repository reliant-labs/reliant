// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Features: the features an organization's owners and admins turn
 * on for it themselves. Today that is GTM (the go-to-market workspace), and
 * only on a deployment that offers it (GTM_ALL_ORGS; the nav lists the page
 * only then, SettingsNavAccess.gtmSwitch).
 *
 * Members read the switch; owners and admins flip it. The server is the
 * control (GtmService.SetGtmOrgEnabled: an owner or admin, as a person), so a
 * refusal arrives with its own words. Turning GTM on shows it in the nav at
 * once: the mutation refreshes every GtmService answer, GetGtmAccess included.
 *
 * Keyed by org: a switch remounts the page, so one org's answer is never
 * shown or acted on in the next.
 */

import { useNavigate } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useSetGtmOrgEnabled } from "@/hooks/gtm-service-hooks_gen";
import { useActiveOrg } from "@/hooks/useOrgs";
import { gtmPath } from "@/lib/paths";
import { formatRelativeTime } from "@/lib/relativeTime";
import { toast } from "@/lib/toast-manager";
import { describeError } from "@/services/controlPlane/environments";
import { canAdministerMembers } from "@/services/controlPlane/members";
import type { MyOrg } from "@/services/controlPlane/orgs";

import { useGtmOrgSwitch } from "@/components/Gtm/shared/orgEnablement";
import { SettingsPageHeader } from "../../SettingsPageHeader";

const TITLE = "Features";
const DESCRIPTION = "Features your organization's owners and admins can turn on for everyone in it.";

export function OrgFeaturesPage() {
  const { active, isLoading } = useActiveOrg();
  if (!active) {
    return (
      <div className="space-y-6">
        <SettingsPageHeader title={TITLE} description={DESCRIPTION} />
        <p className="text-sm text-muted-foreground" role="status">
          {isLoading ? "Loading your organization…" : "You're not in an organization yet."}
        </p>
      </div>
    );
  }
  return <OrgFeatures key={active.id} org={active} />;
}

function OrgFeatures({ org }: { org: MyOrg }) {
  return (
    <div className="forge-ui space-y-6" data-testid="org-features-page">
      <SettingsPageHeader title={TITLE} description={`Features the owners and admins of ${org.name} can turn on for everyone in it.`} />
      <GtmCard org={org} />
    </div>
  );
}

function GtmCard({ org }: { org: MyOrg }) {
  const navigate = useNavigate();
  const isAdmin = canAdministerMembers(org.role);
  const sw = useGtmOrgSwitch();
  const set = useSetGtmOrgEnabled({
    onSuccess: (res) => {
      toast.success(res.enablement?.enabled ? `GTM is on for ${org.name}.` : `GTM is off for ${org.name}.`);
    },
    onError: (err) => toast.error(describeError(err, "Could not change GTM. Try again.")),
  });

  const e = sw.enablement;
  const onByDeployment = e?.onByDeployment === true;
  const on = onByDeployment || (sw.selfServe && e?.enabled === true);
  const changed = e?.updatedAt ? formatRelativeTime(timestampDate(e.updatedAt).toISOString()) : "";

  let note: string | null = null;
  if (sw.loading) note = "Loading…";
  else if (sw.error) note = `Could not load this setting. ${describeError(sw.error)}`;
  else if (onByDeployment) note = `GTM is on for ${org.name} by Reliant, so it cannot be turned off here.`;
  else if (!sw.selfServe) note = "This deployment does not let an organization turn GTM on itself.";
  else if (!isAdmin) note = `Only an owner or admin of ${org.name} can change this.`;
  else if (changed) note = `${e?.enabled ? "Turned on" : "Turned off"} ${changed}.`;

  const canFlip = isAdmin && sw.selfServe && !onByDeployment && !set.isPending;

  return (
    <section className="rounded-xl border border-border bg-card p-4" aria-labelledby="org-feature-gtm" data-testid="org-feature-gtm">
      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0 space-y-1">
          <h2 id="org-feature-gtm" className="text-section text-foreground">
            Go-to-market (GTM)
          </h2>
          <p className="text-ui text-muted-foreground">
            Plan campaigns, keep your positioning and facts in one place, and have agents research and draft posts and emails. Nothing is
            published or sent until a person approves it.
          </p>
        </div>
        <ToggleSwitch
          checked={on}
          onChange={(next) => set.mutate({ orgId: org.id, enabled: next })}
          ariaLabel={`GTM for ${org.name}`}
          disabled={!canFlip}
        />
      </div>
      {(note || on) && (
        <div className="mt-3 flex flex-wrap items-center justify-between gap-3">
          {note ? (
            <p className="text-meta text-muted-foreground" role="status" data-testid="org-feature-gtm-note">
              {note}
            </p>
          ) : (
            <span />
          )}
          {on && (
            <Button variant="ghost" size="sm" onClick={() => void navigate({ to: gtmPath() })}>
              Open GTM
            </Button>
          )}
        </div>
      )}
    </section>
  );
}
