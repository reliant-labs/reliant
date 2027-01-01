import { useEffect, useRef } from "react";
import { useRouterState } from "@tanstack/react-router";
import { privacyConsentKnown, subscribePrivacyConsent } from "../hooks/privacy-queries";
import { trackEvent } from "../lib/analytics";
import { currentSessionOwner, type SessionOwner } from "../lib/auth/sessionOwner";
import { demoLayerRequested } from "../lib/demoLayer";
import { getConfirmedOrgId } from "../lib/orgScope";
import { getBrandEntry, getShell } from "../lib/shell";
import { routeTemplate } from "../lib/pageVisit";
import { consolePageOf } from "./Forge/Console/paths";
import { isSampleApp } from "./Forge/Sample/sampleApp";

/**
 * Sends `product.page_visited` once per resolved navigation. Mounted at the
 * router root so every route, authenticated or not, is covered. A search-only
 * change is not a visit; moving between two ids of one template is.
 *
 * Both the template and the path come from the resolved leaf match. The
 * router's `location` commits ahead of its `matches`, so reading the template
 * from one and the path from the other reports the previous page.
 *
 * Visits made before the user's saved privacy settings load are held, not
 * sent: until then consent reads as the default (enabled), and the runtime
 * replays events queued before telemetry starts, so a returning user who
 * opted out would be tracked. When the settings load, the held visits are
 * sent if analytics is enabled and dropped if not. Each keeps the org it was
 * made in, which may not be the one on screen by then.
 *
 * A held visit made by an account that has since signed out or been replaced
 * is discarded. One made as nobody (signed out, before the session is
 * restored, or mid-change of account) is sent, naming no org: the org store
 * may still hold the previous account's.
 *
 * A page of the forge tour's sample app (Forge/Sample/sampleApp.ts) carries
 * `sample: "true"`: its template is a real console page's, and a funnel must
 * be able to tell a tour's visit from a person's own app.
 *
 * On the public demo's layer (lib/demoLayer.ts) nothing is held: the saved
 * settings there are the sample user's, not the visitor's, whose consent is
 * the demo's notice and their browser (analytics.ts decides it per event).
 */
/**
 * Which brand this page load wears and what chose it, on EVERY visit (both
 * brands), so a funnel can split forge-journey visitors now that one
 * service.name, `reliant-web`, covers every host. Named `brand_journey`, not
 * `journey`: the first visit's `journey` is the landing picker's choice
 * (forgeEntry: forge|workflows), which is a different fact.
 */
function brandProps(): Record<string, string> {
  return { brand_journey: demoLayerRequested() ? "demo" : getShell(), brand_entry: getBrandEntry() };
}

/** Visits held while consent loads; a signed-out stretch keeps only the latest. */
const MAX_HELD_VISITS = 20;

/**
 * `firstVisitProps` ride on this page load's first visit only: the forge
 * shell's landing handoff and journey (ForgeShell/forgeEntry.ts).
 */
export function PageVisitTracker({ firstVisitProps }: { firstVisitProps?: Record<string, string> } = {}) {
  const visit = useRouterState({
    select: (s) => {
      const leaf = s.matches[s.matches.length - 1];
      return leaf ? `${leaf.pathname}\n${routeTemplate(leaf.fullPath)}` : "";
    },
  });
  const previous = useRef<string | undefined>(undefined);
  const held = useRef<{ props: Record<string, string>; org: string | null; owner: SessionOwner }[]>([]);

  useEffect(
    () =>
      subscribePrivacyConsent((consent) => {
        const visits = held.current;
        held.current = [];
        if (!consent.analyticsEnabled) return;
        for (const { props, org, owner } of visits) {
          // An account's visit is never sent under another's.
          if (owner.userId !== null && owner.epoch !== currentSessionOwner().epoch) continue;
          trackEvent("page_visited", props, org);
        }
      }),
    [],
  );

  useEffect(() => {
    if (!visit) return;
    const template = visit.slice(visit.indexOf("\n") + 1);
    const pathname = visit.slice(0, visit.indexOf("\n"));
    const props = {
      ...(previous.current ? {} : firstVisitProps),
      ...brandProps(),
      pageName: template,
      ...(previous.current ? { previousPage: previous.current } : {}),
      ...(isSampleApp(consolePageOf(pathname)?.project) ? { sample: "true" } : {}),
    };
    previous.current = template;
    if (demoLayerRequested() || privacyConsentKnown()) {
      trackEvent("page_visited", props);
    } else {
      const owner = currentSessionOwner();
      held.current.push({ props, org: owner.userId === null ? null : getConfirmedOrgId(), owner });
      if (held.current.length > MAX_HELD_VISITS) held.current.shift();
    }
    // firstVisitProps is fixed for the page load; only a navigation is a visit.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [visit]);

  return null;
}
