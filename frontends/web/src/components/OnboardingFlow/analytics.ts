import { useEffect, useRef } from "react";
import { trackEvent } from "@/lib/analytics";
import { readLandingJourney } from "@/lib/landingAttribution";
import type { LaunchPlan } from "./types";
import { codeSourceForCompute } from "./steps/ComputeStep";

// Bridges the gap between the terminal-step finalize handlers and the
// OnboardingPage unmount cleanup. Without it, the cleanup can't tell
// "user finished" from "user bailed" — both look like unmount — so every
// completion would also fire onboarding_abandoned.
let completedFlag = false;

// How many distinct steps the user has seen this flow. Module-level for the
// same reason as completedFlag: `leaveOnboarding` is called from handlers and
// effects that have no access to OnboardingPage's render state, and an exit
// reason is far more informative paired with how far the user actually got.
let stepsViewed = new Set<string>();

/** Distinct steps viewed in the current flow. */
export function stepsViewedCount(): number {
  return stepsViewed.size;
}

/**
 * The flow ended by leaving for the app (leaveOnboarding's app-bound reasons:
 * a finished step, the returning-user heal, an already-complete arrival). Not
 * an abandonment: the unmount that follows must not report one. The heal ended
 * the flow on the model step and was counted as `onboarding_flow_abandoned`
 * beside its own `onboarding_completed`, so the funnel read people the app had
 * just onboarded as people who gave up.
 */
export function markOnboardingLeftForApp(): void {
  completedFlag = true;
}

export function markOnboardingFinalized(
  plan: Partial<LaunchPlan>,
  source: "new" | "github" | "existing",
): void {
  completedFlag = true;
  trackEvent("onboarding_completed", {
    provider: plan.modelProvider ?? "unknown",
    compute: plan.compute ?? "unknown",
    // code_source is no longer stored on the plan; derive it from the
    // compute + intent the user actually chose.
    code_source: plan.compute
      ? codeSourceForCompute(plan.compute, plan.intent)
      : "unknown",
    intent: plan.intent ?? "unknown",
    project_source: source,
    // The journey the landing page carried (`?journey=`); the in-app choice
    // comes later, at the picker (journey_selected).
    journey: readLandingJourney() ?? "none",
  });
}

export function useOnboardingTracking(currentStep: string): void {
  const flowStartRef = useRef<number | null>(null);
  const stepStartRef = useRef<number | null>(null);
  const lastStepRef = useRef<string | null>(null);

  useEffect(() => {
    flowStartRef.current = Date.now();
    stepStartRef.current = Date.now();
    lastStepRef.current = currentStep;
    completedFlag = false;
    stepsViewed = new Set([currentStep]);
    trackEvent("onboarding_flow_started", {
      initial_step: currentStep,
      journey: readLandingJourney() ?? "none",
    });
    trackEvent("onboarding_flow_step_viewed", { step: currentStep });

    const abandoned = (via: "page_left" | "navigated") => {
      if (!flowStartRef.current || !lastStepRef.current) return;
      trackEvent("onboarding_flow_abandoned", {
        last_step: lastStepRef.current,
        duration_ms: Date.now() - flowStartRef.current,
        via,
      });
    };
    // Closing the tab unmounts nothing. It looks the same as a reload or a
    // redirect to a sign-in or checkout, so `via` keeps the two apart: a later
    // step by the same person means they came back.
    const onPageHide = () => {
      if (!completedFlag) abandoned("page_left");
    };
    window.addEventListener("pagehide", onPageHide);

    return () => {
      window.removeEventListener("pagehide", onPageHide);
      if (completedFlag) {
        completedFlag = false;
        return;
      }
      abandoned("navigated");
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (lastStepRef.current === null || lastStepRef.current === currentStep) {
      return;
    }
    if (stepStartRef.current) {
      trackEvent("onboarding_flow_step_completed", {
        step: lastStepRef.current,
        duration_ms: Date.now() - stepStartRef.current,
      });
    }
    trackEvent("onboarding_flow_step_viewed", { step: currentStep });
    stepsViewed.add(currentStep);
    lastStepRef.current = currentStep;
    stepStartRef.current = Date.now();
  }, [currentStep]);
}
