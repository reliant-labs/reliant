/**
 * One Forge Change's answer on a surface: for the signed-in person, in the org
 * this tab acts in (lib/changesStore.ts for what a change is and is not).
 *
 * The answer is undefined until it is known: the snapshot has loaded, and so
 * has the org the `account` attribute names. The org wait is bounded; past it
 * the change is evaluated with no account, so an account-unit change gives its
 * default and a user-unit change answers as it always does. Within the same
 * bound it also waits out a moment when the record of the evaluation would be
 * dropped (exposureWouldBeLost).
 *
 * The answer is then kept, so a treatment never switches under the person.
 * Switching org evaluates again: one org's answer is never shown in another.
 * An org that arrives after the wait ran out keeps the answer already on
 * screen.
 */

import { useEffect, useRef, useState, useSyncExternalStore } from "react";

import { analyticsOptedOut } from "@reliantlabs/forge-web-runtime";

import { privacyConsentKnown, subscribePrivacyConsent, subscribePrivacyConsentCleared } from "@/hooks/privacy-queries";
import { useAuthIdentity } from "@/lib/auth/use-auth";
import {
  CHANGES_LOAD_TIMEOUT_MS,
  changeContext,
  changesStore,
  isMeasuredPerson,
  startChanges,
} from "@/lib/changesStore";
import { useOrgScope } from "@/lib/orgScope";
import { useRouteOrgScope } from "@/lib/routeOrg";
import { hasControlPlane } from "@/services/controlPlane/config";
import { useActiveOrgStore } from "@/store/activeOrgStore";

import type { ChangeEvalContext, ChangesStore } from "@reliantlabs/forge-web-runtime";

/**
 * The org this tab acts in, as `account` must name it: null when there is
 * none, undefined while that is not known. An org page's org is the committed
 * route's (lib/orgScope.ts). Outside the org tree a saved choice is not enough:
 * the membership list has to have confirmed it (`resolved`), or a person could
 * be answered for an org they have left.
 */
function useChangeAccount(): string | null | undefined {
  const scope = useOrgScope();
  const onOrgPage = useRouteOrgScope((s) => s.scope.kind === "member");
  const userId = useActiveOrgStore((s) => s.userId);
  const resolved = useActiveOrgStore((s) => s.resolved);
  const confirmed = onOrgPage || !hasControlPlane || userId === null || resolved;
  return scope.ready && confirmed ? scope.orgId : undefined;
}

/**
 * Evaluating now would drop the record of it for someone who may allow it: the
 * runtime is shut while this account's analytics setting is still unread
 * (lib/analyticsGate.ts, after a sign-out on the same page). The setting itself
 * never decides the answer, only when it is first asked.
 */
const exposureWouldBeLost = () => !privacyConsentKnown() && analyticsOptedOut();

function subscribeConsent(onChange: () => void): () => void {
  const stopLoads = subscribePrivacyConsent(onChange);
  const stopClears = subscribePrivacyConsentCleared(onChange);
  return () => {
    stopLoads();
    stopClears();
  };
}

/**
 * `read` is a generated accessor (lib/changes_gen.ts) and `fallback` its
 * declared default, returned where there is no snapshot at all. Evaluating is
 * the person's enrollment, so pass `enabled: false` until the surface is about
 * to show.
 */
export function useChange<T>(
  read: (store: ChangesStore, ctx: ChangeEvalContext) => T,
  fallback: T,
  enabled: boolean,
): T | undefined {
  const identity = useAuthIdentity();
  const tabAccount = useChangeAccount();
  // Someone who is never enrolled has no org to wait for.
  const account = isMeasuredPerson(identity) ? tabAccount : null;
  const [loaded, setLoaded] = useState(() => changesStore() !== null);
  const [waitedOut, setWaitedOut] = useState(false);
  const unrecordable = useSyncExternalStore(subscribeConsent, exposureWouldBeLost) && isMeasuredPerson(identity);
  const kept = useRef<{ userId: string | null; account: string | null; value: T } | null>(null);

  useEffect(() => {
    let cancelled = false;
    void startChanges().then(() => {
      if (!cancelled) setLoaded(true);
    });
    return () => {
      cancelled = true;
    };
  }, []);

  const waiting = account === undefined || unrecordable;
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => setWaitedOut(true), CHANGES_LOAD_TIMEOUT_MS);
    return () => {
      clearTimeout(timer);
      setWaitedOut(false);
    };
  }, [waiting]);

  if (!enabled || !loaded || (waiting && !waitedOut)) return undefined;

  const userId = identity?.id ?? null;
  const now = account ?? null;
  const last = kept.current;
  if (last && last.userId === userId && (last.account === null || last.account === now)) {
    last.account = now;
    return last.value;
  }
  const store = changesStore();
  if (!store) return fallback;
  const value = read(store, changeContext(identity, now));
  kept.current = { userId, account: now, value };
  return value;
}
