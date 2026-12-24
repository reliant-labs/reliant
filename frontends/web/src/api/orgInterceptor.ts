// Copyright (c) 2025 Reliant Labs

import { Code, ConnectError, createContextKey, createContextValues, type ContextValues, type Interceptor } from "@connectrpc/connect";
import { currentSessionOwner, isCurrentSessionOwner } from "@/lib/auth/sessionOwner";
import { reportTypedFailure } from "@/lib/errorReporting";
import { getRouteOrgScope, whenRouteOrgSettled, type RouteOrgScope } from "@/lib/routeOrg";
import { hasControlPlane } from "@/services/controlPlane/config";
import { getActiveOrgId, isMachineCredentialUser, useActiveOrgStore } from "@/store/activeOrgStore";

/**
 * Set on a call that deliberately spans every org the caller is in, so the
 * active org is NOT filled in and the server answers for all of them (an unset
 * org_id's documented meaning, e.g. ListDaemonsRequest). Only for reads whose
 * answer is labelled per org on the client (the machine → org map), never for
 * a write: a write that names no org acts in the person's default.
 */
export const acrossAllOrgsKey = createContextKey(false, {
  description: "the call names no org on purpose: it spans every org",
});

/** Context values for a call that spans every org (see acrossAllOrgsKey). */
export function acrossAllOrgs(values: ContextValues = createContextValues()): ContextValues {
  return values.set(acrossAllOrgsKey, true);
}

/**
 * The org an implicitly scoped request names right now, by the committed
 * route's scope (lib/routeOrg.ts), the same authority query keys and explicit
 * `org_id` fields read (lib/orgScope.ts), so the three never disagree
 * (control-plane docs/design/unified-shell-and-projects.md §3.5):
 *
 *   member   the org of the page on screen;
 *   legacy   a page outside the org tree: the tab's active org (the mirror);
 *   pending  an org page not yet resolved: null (the interceptor holds the request);
 *   denied   an org page that names no org of theirs: null (refused).
 */
export function requestOrgId(): string | null {
  const scope = getRouteOrgScope();
  if (scope.kind === "member") return scope.org.id;
  if (scope.kind === "legacy") return getActiveOrgId();
  return null;
}

/** How long a request on an org page still being resolved waits for its org before it is refused. */
export const PENDING_ORG_WAIT_MS = 30_000;

type Refusal = Extract<RouteOrgScope, { kind: "denied" }>["reason"] | "timeout" | "moved" | "account";

const UNCHECKED = "Reliant could not check yet which organization this page is in, so the request was not sent. Try again in a moment.";

/** What each refusal tells the person: only `not-member` says the org is not theirs. */
const REFUSED: Record<Refusal, string> = {
  "not-member": "This page's organization is not one of yours, so the request was not sent (it would have acted in another org).",
  "signed-out": "You are signed out, so the request was not sent. Sign in and try again.",
  error: "Your organizations could not be loaded, so the request was not sent. Check your connection and try again.",
  unresolved: UNCHECKED,
  timeout: UNCHECKED,
  moved: "You went to another page before this page's organization was known, so the request was not sent.",
  account: "Your account changed before the request was sent, so it was not sent.",
};

/** Refusals that nothing else records: a page whose organization stayed unknown. Once per page load. */
const reported = new Set<Refusal>();
function refused(reason: Refusal, rpc: string): ConnectError {
  if ((reason === "timeout" || reason === "unresolved") && !reported.has(reason)) {
    reported.add(reason);
    reportTypedFailure("OrgScopeRefused", `request not sent: page organization ${reason}`, { rpc });
  }
  return new ConnectError(REFUSED[reason], Code.FailedPrecondition);
}

/**
 * Whether `scope`, where the page settled, confirms the org `segment` that was
 * being resolved. A page outside the org tree confirms none, even when the
 * tab's org has that name: the check the request waited for was abandoned.
 */
function confirms(scope: RouteOrgScope, segment: string): boolean {
  const names = (org: string) => org.toLowerCase() === segment.toLowerCase();
  if (scope.kind === "member") return names(scope.org.id) || names(scope.org.slug);
  // Where there are no orgs, an org URL opens the org-less page (lib/orgRouting.ts).
  return !hasControlPlane || isMachineCredentialUser(useActiveOrgStore.getState().userId);
}

/**
 * The org for an implicit request: waits out a pending org page, refuses a
 * denied one. A request that waited is sent only in the org and for the account
 * it was made in: another org's page, a page outside the org tree or another
 * account does not take it over. Another page of the same org does not lose it.
 */
async function implicitOrg(rpc: string): Promise<string | null> {
  let scope = getRouteOrgScope();
  if (scope.kind === "pending") {
    const { segment, accountChange } = scope;
    const owner = currentSessionOwner();
    if (accountChange && owner.userId === null) throw refused("account", rpc);
    let timer: ReturnType<typeof setTimeout> | undefined;
    const timeout = new Promise<null>((resolve) => {
      timer = setTimeout(() => resolve(null), PENDING_ORG_WAIT_MS);
    });
    const settled = await Promise.race([whenRouteOrgSettled(), timeout]);
    clearTimeout(timer);
    if (!settled) throw refused("timeout", rpc);
    // Nobody (userId null) is a page load whose session was still being restored.
    if (owner.userId !== null && !isCurrentSessionOwner(owner)) throw refused("account", rpc);
    // The page may have moved on since it settled: judge where it is now.
    scope = getRouteOrgScope();
    if (scope.kind === "pending") throw refused("moved", rpc);
    if (scope.kind !== "denied" && segment && !confirms(scope, segment)) throw refused("moved", rpc);
  }
  if (scope.kind === "denied") throw refused(scope.reason, rpc);
  return requestOrgId();
}

/**
 * Names the request's org (requestOrgId) on every request whose message has an `org_id` field
 * (control-plane's org-scoped rpcs, docs/orgs.md, and ForgeService, which hands
 * the org to forge's credential helper).
 *
 * One interceptor instead of a field at ~100 call sites is the point: a call
 * site that forgot it would silently act in the default org, which is the
 * "first org of the user" bug in a new place. A caller that names an org
 * itself keeps it (the field is only filled when empty), and a request with no
 * active org outside the org tree (still loading, a machine credential, a
 * signup mid-provisioning) names none, so the server resolves the person's
 * default.
 *
 * On an org page that names no org of the person's (pending, denied) an
 * implicit request never goes out naming none, which the server would answer
 * in their default org: it waits for a pending page to settle, and is refused
 * (FailedPrecondition) on a denied one. A request that names its org
 * itself, or spans every org on purpose (acrossAllOrgs), is not held.
 *
 * Except on a pending page, this runs synchronously before timeout and
 * asynchronous authentication in the canonical chain, so the org is the one
 * of the page that made the call. It runs once per logical call, not per
 * retry, so a later selection cannot retarget either a named org or an
 * initially unset one.
 *
 * Streaming requests are left alone: their request is an async iterable, and
 * no org-scoped control-plane rpc the web calls streams.
 */
export const orgInterceptor: Interceptor = (next) => async (req) => {
  if (!req.stream && !req.contextValues.get(acrossAllOrgsKey)) {
    const field = req.method.input.fields.find((f) => f.name === "org_id");
    if (field) {
      const message = req.message as Record<string, unknown>;
      const key = field.localName;
      if (!message[key]) {
        const scope = getRouteOrgScope();
        const orgId = scope.kind === "member" || scope.kind === "legacy" ? requestOrgId() : await implicitOrg(req.method.name);
        if (orgId) message[key] = orgId;
      }
    }
  }
  return await next(req);
};
