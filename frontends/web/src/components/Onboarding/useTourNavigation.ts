/**
 * Tour Navigation Hook
 *
 * Single source of truth for "which journey and step is the tour on" and "how
 * do I move between steps". The active step lives in the URL as
 * `?tour=<journey>:<step>` (grammar: tourParam.ts); this hook reads/writes
 * that param via tanstack-router. Every transition is the direct result of a
 * user action (a click, or a step's `advanceOn`) — no effect here pushes a
 * route.
 *
 * `?tour=` survives navigations that don't mention it (the root route
 * retains it, routes.tsx), so a journey can span pages the user moves
 * between; every exit below clears it explicitly with `tour: undefined`.
 *
 * Journey analytics fire here, because only here is it known how a step was
 * completed (journeyAnalytics.ts). `useTourStore` is the persistence layer.
 *
 * Shell-neutral: nothing here needs Reliant's daemon or chat unless a
 * journey ends without its own `finish` target in the Reliant shell.
 */

import { startTransition, useCallback } from "react";
import { useNavigate, useRouter, useSearch } from "@tanstack/react-router";
import { useTourStore } from "../../store/tourStore";
import { orgFreePath } from "@/lib/paths/org";
import { dropLandingJourney } from "../../lib/landingAttribution";
import { trackEvent } from "../../lib/analytics";
import {
  activeJourneySteps,
  firstStepId,
  getJourney,
  getJourneyStep,
  nextStepId,
  previousStepId,
  resolveTour,
  type ResolvedTour,
} from "./journeys/registry";
import {
  formatTourParam,
  parseTourParam,
  pickerParam,
  type JourneyId,
  type JourneySource,
} from "./tourParam";
import { getReliantTourHooks, getTourShell } from "./tourShell";
import {
  trackJourneyCompleted,
  trackJourneySelected,
  trackJourneySkipped,
  trackJourneyStepCompleted,
} from "./journeyAnalytics";
import type { JourneyRoute, JourneyStep, RouteTarget, StepCompletionVia } from "./types";

/** Reliant's API-key prompt after a tour (journeys/catalog.ts installs it; no other shell has one). */
async function promptApiKeyIfNeededAfterTour(): Promise<void> {
  if (getTourShell() !== "reliant") return;
  await getReliantTourHooks()?.afterTour();
}

/** Whether `pathname` is on a step's page. */
export function isOnRoute(route: JourneyRoute | undefined, pathname: string): boolean {
  // Both org-less: a step's page is the same page in either form (`/o/<org>/…`).
  if (!route) return true;
  const path = orgFreePath(pathname);
  return [route.path, ...(route.alsoAt ?? [])].some((prefix) => path.startsWith(orgFreePath(prefix)));
}

/** Where a route sends the user, given the journey's context; null when it can't be built yet. */
export function routeTarget(route: JourneyRoute, journey: JourneyId): RouteTarget | null {
  if (!route.open) return { to: route.path };
  if (typeof route.open !== "function") return route.open;
  try {
    return route.open(useTourStore.getState().contexts?.[journey] ?? {});
  } catch {
    return null;
  }
}

/** A target's path with its `$params` filled in. */
export function targetPath(target: RouteTarget): string {
  return target.to.replace(/\$([A-Za-z0-9_]+)/g, (_, name: string) => encodeURIComponent(target.params?.[name] ?? ""));
}

function runHook(hook: (() => void) | undefined): void {
  try {
    hook?.();
  } catch {
    // A content hook must never wedge the tour.
  }
}

type Search = Record<string, unknown>;

/** Where a `returnToStart` journey was started (its context key): the page and its search, `tour` left out. */
export const TOUR_ORIGIN_KEY = "startedFrom";

export interface TourOrigin {
  pathname: string;
  search: Search;
}

function isOrigin(value: unknown): value is TourOrigin {
  return !!value && typeof value === "object" && typeof (value as TourOrigin).pathname === "string";
}

/** Whether `journey` returns to where it was started, in this shell. */
function returnsToStart(journey: JourneyId): boolean {
  try {
    return getJourney(journey).returnToStart?.(getTourShell()) ?? false;
  } catch {
    return false;
  }
}

/** The recorded start of `journey`, when it returns there. */
export function tourOriginOf(journey: JourneyId): TourOrigin | null {
  if (!returnsToStart(journey)) return null;
  const origin = useTourStore.getState().contexts?.[journey]?.[TOUR_ORIGIN_KEY];
  return isOrigin(origin) ? origin : null;
}

/** Whether `pathname` is a page one of `journey`'s steps lives on: starting there is not a start to return to. */
function onJourneyPage(journey: JourneyId, pathname: string): boolean {
  return activeJourneySteps(journey).some((candidate) => !!candidate.route && isOnRoute(candidate.route, pathname));
}

export interface StepRef {
  journey: JourneyId;
  stepId: string;
}

// ─── Hook ───────────────────────────────────────────────────────────────────

export interface TourNavigation {
  /** What `?tour=` resolves to; null when no tour is open. */
  tour: ResolvedTour | null;
  /** A journey step is open. */
  isWizardActive: boolean;
  isPickerOpen: boolean;
  currentJourney: JourneyId | null;
  currentStepId: string | null;
  /** Open a step, going to its page (route) first when it has one. */
  goToStep: (journey: JourneyId, stepId: string) => void;
  /** Go to the open step's page (the "Open <page>" card's button). */
  openStepPage: (journey: JourneyId, route: JourneyRoute) => void;
  /** Start a journey at its first step (or `atStep`) and record the choice. */
  startJourney: (
    journey: JourneyId,
    source: JourneySource,
    extra?: Record<string, string>,
    atStep?: string,
  ) => void;
  /** Open the journey picker. */
  openPicker: (source?: "menu") => void;
  /** Close the picker without choosing. */
  dismissPicker: () => Promise<void>;
  /** Strip `?tour=`, staying on the page. */
  exitTour: () => void;
  /**
   * Complete the step and move on. `from` pins the step being completed: an
   * `advanceOn` that fires after the user already moved is ignored rather
   * than skipping the step they are now on. On the last step, "action" only
   * completes it; the user still clicks Finish.
   */
  advance: (via: Exclude<StepCompletionVia, "skip">, from?: StepRef) => Promise<void>;
  /** "Skip step": the step's own `skip.run` first (if any), then move on. */
  skipStep: () => Promise<void>;
  goBack: () => void;
  /** "End tour": record it skipped and where it ended (for Resume). */
  skipAll: () => Promise<void>;
  /** Finish the journey; with `then`, start that journey instead of landing. */
  finish: (then?: JourneyId) => Promise<void>;
}

export function useTourNavigation(): TourNavigation {
  const navigate = useNavigate();
  const router = useRouter();
  // Reading via { strict: false } so the hook works at the root (which has no
  // search schema). The wizard is mounted globally — we can't constrain `from`.
  const search = useSearch({ strict: false }) as { tour?: unknown };
  const tour = resolveTour(parseTourParam(search.tour));
  const step = tour?.kind === "step" ? tour : null;
  const currentJourney = step?.journey ?? null;
  const currentStepId = step?.stepId ?? null;

  // With `to` omitted the router can't resolve which route's search schema
  // applies, so it types the reducer's return as `never`; the runtime
  // contract (merge into the current search) is route-agnostic.
  // Each step's navigation is a transition: the step's page renders as
  // non-urgent work, so the Next tap itself is not held behind it.
  const setTourParam = useCallback(
    (value: string | undefined) => {
      startTransition(() => {
        void navigate({
          search: ((prev: Search) => ({ ...prev, tour: value })) as never,
        });
      });
    },
    [navigate],
  );

  const navigateTo = useCallback(
    (target: RouteTarget, tourValue: string | undefined) => {
      const here = orgFreePath(router.history.location.pathname) === orgFreePath(targetPath(target));
      startTransition(() => {
        void navigate({
          to: target.to,
          params: target.params,
          // Already on the page: merge, so params the page keeps (a project,
          // an open trace) survive. Elsewhere: the target's own search.
          search: ((prev: Search) =>
            here ? { ...prev, ...target.search, tour: tourValue } : { ...target.search, tour: tourValue }) as never,
        } as never);
      });
    },
    [navigate, router],
  );

  const goToStep = useCallback(
    (journey: JourneyId, stepId: string) => {
      const tourValue = formatTourParam(journey, stepId);
      const route = getJourneyStep(journey, stepId)?.route;
      const onPage = isOnRoute(route, router.history.location.pathname);
      // A step whose route names an explicit target goes there (its search
      // too, e.g. `view=traces`); a bare path only when we're off it.
      const target = route && (route.open || !onPage) ? routeTarget(route, journey) : null;
      if (target) navigateTo(target, tourValue);
      else setTourParam(tourValue);
    },
    [router, navigateTo, setTourParam],
  );

  const openStepPage = useCallback(
    (journey: JourneyId, route: JourneyRoute) => {
      const target = routeTarget(route, journey);
      if (target) navigateTo(target, (router.latestLocation.search as Search).tour as string | undefined);
    },
    [navigateTo, router],
  );

  // The step the URL is on right now — read fresh from the router, not from
  // this render, because advanceOn fires from listeners that outlive it.
  const liveStep = useCallback((): (StepRef & { step: JourneyStep }) | null => {
    const live = resolveTour(parseTourParam((router.latestLocation.search as Search).tour));
    return live?.kind === "step" ? { journey: live.journey, stepId: live.stepId, step: live.step } : null;
  }, [router]);

  /**
   * Leave the tour at the end of a journey. A journey's `finish` target for
   * this shell wins; Reliant's default is the chat, in ONE navigation (the
   * destination clears `tour`, so the tour never vanishes while the user
   * still sits on the last step's page); elsewhere, strip `?tour=`.
   */
  const land = useCallback(
    async (journey: JourneyId) => {
      // A journey of pages to keep exploring (the public demo's) just closes where the visitor is.
      if (getJourney(journey).closeInPlace) {
        setTourParam(undefined);
        return;
      }
      const shell = getTourShell();
      const origin = tourOriginOf(journey);
      const target = getJourney(journey).finish?.(shell);
      if (origin) {
        useTourStore.getState().setJourneyContext(journey, { [TOUR_ORIGIN_KEY]: undefined });
        await navigate({ to: origin.pathname, search: { ...origin.search, tour: undefined } } as never);
      } else if (target) {
        await navigate({ to: target.to, params: target.params, search: { ...target.search, tour: undefined } } as never);
      } else if (shell === "reliant" && getReliantTourHooks()) {
        await getReliantTourHooks()!.landOnChat(navigate as (options: never) => Promise<void>);
      } else {
        setTourParam(undefined);
      }
      void promptApiKeyIfNeededAfterTour();
    },
    [navigate, setTourParam],
  );

  const exitTour = useCallback(() => setTourParam(undefined), [setTourParam]);

  const startJourney = useCallback(
    (journey: JourneyId, source: JourneySource, extra?: Record<string, string>, atStep?: string) => {
      const first = atStep && getJourneyStep(journey, atStep) ? atStep : firstStepId(journey);
      if (!first) return;
      trackJourneySelected(journey, source, extra);
      dropLandingJourney();
      const store = useTourStore.getState();
      void store.setLastJourney(journey);
      void store.setResumeStep(null);
      // Where leaving the tour returns to (returnToStart): this page, unless it is one of the journey's own.
      if (returnsToStart(journey)) {
        const { pathname, search } = router.latestLocation;
        if (!onJourneyPage(journey, pathname)) {
          const { tour: _tour, ...rest } = search as Search;
          store.setJourneyContext(journey, { [TOUR_ORIGIN_KEY]: { pathname, search: rest } satisfies TourOrigin });
        }
      }
      goToStep(journey, first);
    },
    [goToStep, router],
  );

  const openPicker = useCallback(
    (source?: "menu") => setTourParam(pickerParam(source)),
    [setTourParam],
  );

  const dismissPicker = useCallback(async () => {
    const fromOnboarding = tour?.kind === "picker" && tour.source === "onboarding";
    trackJourneySkipped("none", "picker");
    dropLandingJourney();
    exitTour();
    await useTourStore.getState().markTourCompleted();
    if (fromOnboarding) void promptApiKeyIfNeededAfterTour();
  }, [tour, exitTour]);

  const finish = useCallback(
    async (then?: JourneyId) => {
      const live = liveStep();
      if (!live) return;
      const { journey, stepId, step: current } = live;
      runHook(current.onComplete);
      trackJourneyStepCompleted(journey, stepId, "next");
      trackJourneyCompleted(journey);
      // The funnel marker the stall alert counts on; `journey` splits it.
      trackEvent("onboarding_completed", {
        journey,
        totalSteps: activeJourneySteps(journey).length,
      });
      const store = useTourStore.getState();
      await store.completeStep(formatTourParam(journey, stepId));
      void store.setResumeStep(null);
      if (then) {
        // Leaving for the other journey: this one's start is not where that one ends.
        if (returnsToStart(journey)) store.setJourneyContext(journey, { [TOUR_ORIGIN_KEY]: undefined });
        void store.markTourCompleted(journey, "completed");
        startJourney(then, "picker", { from_journey: journey });
        return;
      }
      await store.markTourCompleted(journey, "completed");
      await land(journey);
    },
    [liveStep, startJourney, land],
  );

  const advance = useCallback(
    async (via: Exclude<StepCompletionVia, "skip">, from?: StepRef) => {
      const live = liveStep();
      if (!live) return;
      if (from && (from.journey !== live.journey || from.stepId !== live.stepId)) return;
      const next = nextStepId(live.journey, live.stepId);
      if (!next) {
        if (via === "next") await finish();
        return;
      }
      runHook(live.step.onComplete);
      trackJourneyStepCompleted(live.journey, live.stepId, via, live.step.signal);
      await useTourStore.getState().completeStep(formatTourParam(live.journey, live.stepId));
      goToStep(live.journey, next);
    },
    [liveStep, finish, goToStep],
  );

  const skipStep = useCallback(async () => {
    const live = liveStep();
    if (!live) return;
    const { journey, stepId, step: current } = live;
    if (current.skip?.run) {
      const store = useTourStore.getState();
      try {
        await current.skip.run({
          context: store.contexts?.[journey] ?? {},
          setContext: (patch) => useTourStore.getState().setJourneyContext(journey, patch),
        });
      } catch {
        // The step reports its own failure (a toast) and the user stays put.
        return;
      }
    }
    const next = nextStepId(journey, stepId);
    if (!next) {
      await finish();
      return;
    }
    runHook(current.onComplete);
    trackJourneyStepCompleted(journey, stepId, "skip");
    await useTourStore.getState().skipStep(formatTourParam(journey, stepId));
    goToStep(journey, next);
  }, [liveStep, finish, goToStep]);

  const goBack = useCallback(() => {
    const live = liveStep();
    if (!live) return;
    const prev = previousStepId(live.journey, live.stepId);
    if (prev) {
      goToStep(live.journey, prev);
      return;
    }
    // Back off the first step closes the tour: where it was started, for a journey that returns there.
    const origin = tourOriginOf(live.journey);
    if (!origin) {
      exitTour();
      return;
    }
    useTourStore.getState().setJourneyContext(live.journey, { [TOUR_ORIGIN_KEY]: undefined });
    void navigate({ to: origin.pathname, search: { ...origin.search, tour: undefined } } as never);
  }, [liveStep, goToStep, exitTour, navigate]);

  const skipAll = useCallback(async () => {
    const live = liveStep();
    if (!live) return;
    trackJourneySkipped(live.journey, live.stepId);
    const store = useTourStore.getState();
    void store.setResumeStep(formatTourParam(live.journey, live.stepId));
    // Mark every remaining step skipped in memory, then persist ONCE via
    // markTourCompleted: a save per step made "Skip tour" take ~10s.
    store.markRemainingSkipped(
      activeJourneySteps(live.journey).map((s) => formatTourParam(live.journey, s.id)),
    );
    await store.markTourCompleted(live.journey, "skipped");
    await land(live.journey);
  }, [liveStep, land]);

  return {
    tour,
    isWizardActive: step !== null,
    isPickerOpen: tour?.kind === "picker",
    currentJourney,
    currentStepId,
    goToStep,
    openStepPage,
    startJourney,
    openPicker,
    dismissPicker,
    exitTour,
    advance,
    skipStep,
    goBack,
    skipAll,
    finish,
  };
}
