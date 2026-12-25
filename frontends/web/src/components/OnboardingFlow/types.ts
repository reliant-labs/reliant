// Intent values the rendered onboarding wizard can actually set, all from
// ProjectChoiceStep: build and deploy an app, work in an existing repository,
// or just chat. deriveStep / getStepsForPlan / codeSourceForCompute branch
// only on "existing_codebase" (the one with a further step); "build_app" and
// "chat" differ only in where the user lands (leaveOnboarding).
export type OnboardingIntent = "build_app" | "existing_codebase" | "chat";

export type ComputeChoice =
  | "cloud_free_trial"
  | "cloud_paid"
  | "local_daemon"
  | "undecided";

/**
 * The cloud compute choices, as data rather than as a comparison repeated at
 * each decision point.
 *
 * Cloud-ness drives four separate things — which steps exist, which step is
 * current, whether `DaemonConnectingGate` renders, and where the default
 * project path points — and it used to be spelled `=== "cloud_free_trial"` at
 * every one of them. `cloud_paid` is an equally valid `ComputeChoice` that
 * `launchPlanSchema` accepts, so each of those sites silently treated a paid
 * plan as local: it routed to the local project picker and never rendered the
 * gate, which is the `458a830c` failure still live on the paid path.
 */
const CLOUD_COMPUTE_CHOICES = ["cloud_free_trial", "cloud_paid"] as const;

/**
 * Whether a compute choice runs on our infrastructure rather than the user's.
 *
 * The single definition of cloud-ness. Adding a third hosted tier means adding
 * it to {@link CLOUD_COMPUTE_CHOICES} and nothing else.
 */
export function isCloudCompute(
  compute: ComputeChoice | undefined,
): compute is (typeof CLOUD_COMPUTE_CHOICES)[number] {
  return (
    compute !== undefined &&
    (CLOUD_COMPUTE_CHOICES as readonly string[]).includes(compute)
  );
}

/**
 * A free sandbox trial just claimed (StartTrialButton): it goes straight to a
 * chat, through the finish step, with no brief offer and no "what first".
 */
export function isTrialStart(plan: Partial<LaunchPlan>): boolean {
  return plan.compute === "cloud_free_trial" && plan.intent === "chat";
}

export type CodeSource =
  | "new_project"
  | "github_repo"
  | "local_folder"
  | "sample_project";

export type ModelProvider =
  | "reliant_credits"
  | "openai"
  | "anthropic"
  | "openrouter"
  | "copilot"
  | "antigravity"
  | "other"
  | "not_configured";

export interface LaunchPlan {
  intent: OnboardingIntent;
  compute: ComputeChoice;
  repo?: {
    provider: "github" | "gitlab" | "bitbucket";
    url: string;
    branch?: string;
  };
  localPath?: string;
  projectName?: string;
  workflowId: string;
  modelProvider: ModelProvider;
  workflowParams?: Record<string, unknown>;
  /**
   * Idempotency key for {@link commitLaunchPlan}, stable for one onboarding
   * run and minted on first arrival at the commit point.
   *
   * It lives in the plan rather than in component state precisely because the
   * plan lives in the URL: a reload mid-provision returns with the same key, so
   * the commit resumes instead of provisioning a second machine.
   *
   * REMOVED alongside it: `daemonProvisioning`. Provisioning is no longer
   * something a step starts and records in the URL — it is what the commit
   * point does, and its progress is server state the gate reads.
   */
  commitKey?: string;
  /**
   * The compute plan the user picked on the checkout step, e.g.
   * `plan_compute_m`. Written to the URL so the choice survives a reload
   * mid-payment — the one moment where losing it is most expensive.
   */
  computePlanId?: string;
  /**
   * AI credit the user chose to buy, in cents. Set only for
   * `reliant_credits` against an unfunded wallet.
   */
  aiCreditCents?: number;
  /**
   * A compute subscription has been confirmed BY THE SERVER for this account.
   *
   * ── Why this is per-leg and not one `paid` verdict ────────────────────
   *
   * There used to be a single `paid?: boolean` meaning "every purchase this
   * plan owed has been confirmed". It recorded a VERDICT without recording
   * what was bought, and nothing invalidated it when the bill changed
   * underneath — so this sequence, entirely through UI the flow renders,
   * reached a provisioned cloud plan that was never paid for:
   *
   *   local compute + Reliant's models, empty wallet → pay for AI credit →
   *   Back, Back → choose CLOUD compute → `requiresPayment` says a monthly
   *   subscription is owed, the flag says the bills are settled, and
   *   derivation walks past the only screen that can charge.
   *
   * Naming the leg fixes it at the root rather than at the symptom. A credit
   * purchase cannot satisfy a compute bill because it does not write this
   * field, so no Back sequence can make it appear to.
   *
   * ── Why it is not cleared on Back instead ─────────────────────────────
   *
   * Both legs are ACCOUNT-level entitlements — a subscription and a wallet
   * balance, not properties of the plan branch that bought them — so a
   * confirmed purchase stays true however the user edits their plan
   * afterwards. Clearing it would re-charge someone who backs out of a choice
   * and returns to it, which trades a money bug for a worse money bug.
   *
   * ── The rule these fields must never break ────────────────────────────
   *
   * Never written from Stripe's `onComplete`, which is a presentation signal:
   * the iframe reporting a finished payment and our webhook having granted
   * entitlement can be seconds apart, and the second one can fail. Written
   * from `CheckoutStep.finish`, which runs only after the facts have been
   * re-read and the server agrees the debt is cleared.
   *
   * Its job in the URL is to bridge the lag between a webhook landing and the
   * entitlement query refetching: without it, a confirmed purchase derives the
   * user straight back to a payment they already made.
   */
  computeSettled?: boolean;
  /**
   * Wallet credit has been confirmed BY THE SERVER for this account.
   *
   * The credit half of the pair. See {@link LaunchPlan.computeSettled} for why
   * settlement is recorded per-leg and why it survives Back.
   */
  creditSettled?: boolean;
  /**
   * The compute step resolved itself — the user already had a usable daemon,
   * so it auto-advanced without ever asking a question.
   *
   * Recorded because a step the user never saw must not behave as one they
   * did: it is hidden from the progress bar (showing "1 Daemon" implies a
   * choice they were never offered), and Back is suppressed on the step after
   * it. Back would otherwise clear `compute`, re-derive the compute step, and
   * immediately auto-skip forward again — a button that visibly does nothing.
   */
  computeAutoSkipped?: boolean;
  /**
   * The answer to the daily brief offer (BriefStep): "on" to create the
   * person's brief trigger when onboarding completes, "off" when they turned
   * it off or skipped. Absent until they answer. Recording it is all the step
   * does; the trigger is made by the terminal step, after CompleteOnboarding
   * (applyBriefChoice.ts).
   */
  brief?: BriefChoice;
}

export type BriefChoice = "on" | "off";

export interface StepConfig {
  id: string;
  label: string;
  category: string;
  component: React.ComponentType<StepProps>;
  order: number;
}

export interface StepProps {
  plan: Partial<LaunchPlan>;
  updatePlan: (updates: Partial<LaunchPlan>) => Promise<void> | void;
  onNext: () => void;
  onBack: () => void;
  /** Where OnboardingGate found the user; the terminal steps' exit lands there (leaveOnboarding). */
  returnTo?: string;
}

export type OnboardingState = "not_started" | "in_progress" | "completed";