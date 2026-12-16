// Copyright (c) 2026 Reliant Labs

/**
 * /forge/ml/$view (org form /o/<org>/ml/$view): the ML tab, behind its gate.
 *
 * THE GATE. Every ML route first reads the org's entitlements
 * (OrganizationService.GetMyOrgEntitlements, cached for a minute). Without
 * `ml` enabled — or as soon as any ML read answers FEATURE_NOT_ENTITLED,
 * after a revocation — the route renders the one access page (MlAccessPage),
 * never an error. The server decides; this only predicts it.
 *
 * A refused read latches the access page for ITS org only, until the
 * entitlement changes: a re-read that says disabled (the cache agrees now,
 * so a later grant opens the pages), a new grant, or a recorded request for
 * access followed by an entitlement refresh. A re-read that still says enabled
 * under the same grant keeps the latch, so a server whose entitlement and
 * ML reads disagree shows the access page instead of re-reading in a loop.
 *
 * A control plane that has no GetMyOrgEntitlements yet (Unimplemented) has
 * no ML either: the access page, whose request then falls back to email.
 *
 * In the demo shell the fixture pack answers every call, `ml` enabled
 * included, so the pages render with no branch on the shell here.
 *
 * MOUNTABLE ANYWHERE. Each view (./<Area>/Ml<Area>View.tsx) is a
 * self-contained route component: it takes the drill-down segments under its
 * path (`sub`), reads its own data through the gate's org (kit/useMl) and its
 * own state from the URL search (kit/links useMlSearch). So a view can be
 * mounted under another area of the console (Deployments, Observability,
 * Inbox) by wrapping it in <MlGatedView>, with no change to the view.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { useParams } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { Cpu, RefreshCw } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import { mlKeys, useMlEntitlement, useMlOrg } from "@/hooks/ml-queries";
import { mlErrorKind } from "@/services/controlPlane/ml/errors";
import type { OrgEntitlement } from "@/services/controlPlane/ml/types";
import { obsErrorMessage } from "@/services/controlPlane/observability/errors";

import { isMlView, ML_VIEWS, type MlView } from "../Console/paths";
import { ObsLoadingRows, StateFrame } from "../Observability/ObsStates";
import { MlAccessPage } from "./MlAccessPage";
import { useMlScope, type MlScope } from "./kit/scope";
import { MlGateContext, type MlGate } from "./MlParts";
import { MlEvalsView } from "./Evals/MlEvalsView";
import { MlFleetView } from "./Fleet/MlFleetView";
import { MlInferenceView } from "./Inference/MlInferenceView";
import { MlModelsView } from "./Models/MlModelsView";
import { MlOverviewView } from "./Overview/MlOverviewView";
import { MlQueuesView } from "./Queues/MlQueuesView";
import { MlRecommendationsView } from "./Recommendations/MlRecommendationsView";
import { MlSetupView } from "./Setup/MlSetupView";
import { MlTrainingView } from "./Training/MlTrainingView";

export function MlRoute() {
  const params = useParams({ strict: false }) as { view?: string; _splat?: string };
  const view: MlView = isMlView(params.view) ? params.view : ML_VIEWS[0];
  const sub = useMemo(() => (params._splat ?? "").split("/").filter(Boolean).map(safeDecode), [params._splat]);
  // The apps the shell shows (kit/scope.ts): a project read covers them.
  const scope = useMlScope();
  return <MlGatedView view={view} sub={sub} scope={scope} />;
}

function safeDecode(segment: string): string {
  try {
    return decodeURIComponent(segment);
  } catch {
    return segment;
  }
}

export interface MlGatedViewProps {
  view: MlView;
  /** The drill-down under the view's path: `["llama-8b-support-v3", "phases", "sft"]`. */
  sub?: readonly string[];
  /** The apps the pages show (kit/scope.ts useMlScope); the org's when absent. */
  scope?: MlScope;
}

/** The gate and the page, free of the router: what tests and the preview render. */
export function MlGatedView({ view, sub = NO_SUB, scope = ORG_WIDE }: MlGatedViewProps) {
  const org = useMlOrg();
  const orgId = org.orgId;
  const entitlement = useMlEntitlement(orgId);
  const qc = useQueryClient();
  const ml = entitlement.data ?? null;
  // An ML read refused for lack of the entitlement since the gate read it:
  // the org it was refused for, and the grant the gate believed in then.
  const [refusal, setRefusal] = useState<MlRefusal | null>(null);
  const grantedAtMs = ml?.grantedAtMs ?? null;
  const reportNotEntitled = useCallback(() => {
    if (!orgId) return;
    setRefusal((prev) => (prev?.orgId === orgId ? prev : { orgId, grantedAtMs }));
    void qc.invalidateQueries({ queryKey: mlKeys.entitlements(orgId) });
  }, [orgId, grantedAtMs, qc]);
  const recover = useCallback(
    (id: string) => {
      setRefusal(null);
      // A refused read's cached answer would refuse again the moment its page reopens.
      void qc.resetQueries({ queryKey: mlKeys.all(id), predicate: (q) => q.queryKey[2] !== "entitlements" });
    },
    [qc],
  );
  useEffect(() => {
    if (!refusal) return;
    // Another org: the latch was never about it (its reads were dropped with the switch).
    if (refusal.orgId !== orgId) setRefusal(null);
    // A failed refresh leaves the previous grant cached. Release the latch
    // while the error frame offers Retry, so a successful retry can reopen ML.
    else if (entitlement.error || (ml && refusalSettled(refusal, ml))) recover(refusal.orgId);
  }, [refusal, orgId, ml, entitlement.error, recover]);
  const refused = refusal !== null && refusal.orgId === orgId;
  // A recorded request refetches the entitlement FIRST, then re-evaluates the
  // refused read once, against that fresh answer: a grant that is now enabled
  // opens the pages, one that is disabled keeps the access page. A server that
  // still refuses under an unchanged grant relatches once (the page then says
  // "Requested on …" with the button disabled), so a request never starts a
  // re-read loop, and only a changed entitlement reopens ML after that.
  // Only a refresh that succeeded re-evaluates: a failed one leaves the latch
  // and the cached reads alone, and the gate shows the entitlement error with
  // its Retry (the same path as any failed entitlement read, above).
  const onRequestRecorded = useCallback(() => {
    if (!orgId) return;
    qc.refetchQueries({ queryKey: mlKeys.entitlements(orgId), exact: true }, { throwOnError: true }).then(
      () => recover(orgId),
      () => undefined,
    );
  }, [orgId, qc, recover]);
  const appsKey = scope.apps?.join(",") ?? null;
  const gate = useMemo<MlGate | null>(() => (orgId ? { orgId, reportNotEntitled, apps: appsKey === null ? null : appsKey ? appsKey.split(",") : [] } : null), [orgId, reportNotEntitled, appsKey]);

  if (org.isLoading || (orgId && entitlement.isLoading) || !scope.ready) {
    return (
      <Card padding="none" data-testid="ml-gate-loading">
        <ObsLoadingRows rows={4} testId="ml-gate-loading-rows" />
      </Card>
    );
  }
  if (!orgId || !gate) {
    return (
      <StateFrame testId="ml-no-org" tone={org.error ? "error" : "neutral"} icon={<Cpu className="h-4 w-4" />} title="No organization to show ML for">
        <p>{org.error ? obsErrorMessage(org.error) : "Sign in to an organization to see its ML workloads."}</p>
      </StateFrame>
    );
  }
  // Unimplemented: keep access requests usable across control-plane deploys.
  const requestViaEmail = !!entitlement.error && mlErrorKind(entitlement.error) === "no-data";
  const unreadable = entitlement.error && !requestViaEmail ? entitlement.error : null;
  if (unreadable) {
    return (
      <StateFrame
        testId="ml-gate-error"
        tone="error"
        icon={<Cpu className="h-4 w-4" />}
        title="Couldn't check this organization's access to ML"
        actions={
          <Button variant="outline" size="sm" leftIcon={<RefreshCw className="h-3.5 w-3.5" />} onClick={() => void entitlement.refetch()} disabled={entitlement.isFetching}>
            Retry
          </Button>
        }
      >
        <p className="break-words font-mono text-meta">{obsErrorMessage(unreadable)}</p>
      </StateFrame>
    );
  }
  if (requestViaEmail || refused || !ml?.enabled) {
    // Keyed by org: a request made for one org never shows, or disables the button, for another.
    return <MlAccessPage key={orgId} orgId={orgId} entitlement={requestViaEmail ? null : ml} requestViaEmail={requestViaEmail} view={view} source={refused ? "refused" : "entitlement"} onRequestRecorded={onRequestRecorded} />;
  }
  return (
    <MlGateContext.Provider value={gate}>
      <MlPage view={view} sub={sub} />
    </MlGateContext.Provider>
  );
}

const NO_SUB: readonly string[] = [];
const ORG_WIDE: MlScope = { apps: null, ready: true };

interface MlRefusal {
  orgId: string;
  /** The grant the entitlement reported when the read was refused. */
  grantedAtMs: number | null;
}

/** The entitlement has changed since the refusal: disabled now (the cache agrees), or granted anew. */
function refusalSettled(refusal: MlRefusal, ml: OrgEntitlement): boolean {
  return !ml.enabled || ml.grantedAtMs !== refusal.grantedAtMs;
}

/** The view for `view`, given its drill-down. */
export function MlPage({ view, sub = NO_SUB }: MlGatedViewProps) {
  switch (view) {
    case "overview":
      return <MlOverviewView sub={sub} />;
    case "runs":
      return <MlTrainingView sub={sub} />;
    case "evals":
      return <MlEvalsView sub={sub} />;
    case "models":
      return <MlModelsView sub={sub} />;
    case "inference":
      return <MlInferenceView sub={sub} />;
    case "fleet":
      return <MlFleetView sub={sub} />;
    case "queues":
      return <MlQueuesView sub={sub} />;
    case "recommendations":
      return <MlRecommendationsView sub={sub} />;
    case "setup":
      return <MlSetupView sub={sub} />;
  }
}
