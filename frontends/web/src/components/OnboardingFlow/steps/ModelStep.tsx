import { useCallback, useMemo, useState } from "react";
import {
  CheckCircle2,
  ExternalLink,
  Eye,
  EyeOff,
  KeyRound,
  Loader2,
  XCircle,
} from "lucide-react";
import { addProviderApiKeyRefresh } from "@/hooks/provider-account-queries";
import { useAddProviderAPIKey } from "@/hooks/provider-account-service-hooks_gen";
import { useValidateProviderAPIKey } from "@/hooks/settings-service-hooks_gen";
import { cn } from "@/lib/utils";
import { logger } from "@/lib/logger";
import {
  useCodexOAuth,
  useClaudeOAuth,
  useAntigravityOAuth,
  useCopilotOAuth,
  useOAuthAvailability,
} from "@/hooks";
import {
  isRedirectOAuthProvider,
  resolveOAuthFlow,
  type RedirectOAuthProvider,
} from "@/lib/oauth-providers";
import { ProviderLogo } from "@/components/icons/ProviderLogo";
import { OAuthHelperPanel } from "@/components/OAuthHelperPanel";
import { CopilotDevicePanel } from "@/components/CopilotDevicePanel";
import { useWalletOverview } from "@/hooks/useReliantAIQueries";
import { CreditAmountPicker } from "@/components/Billing/CreditAmountPicker";
import { RedeemCouponForm } from "@/components/RedeemCouponForm";
import {
  TOPUP_PRESETS_CENTS,
} from "@/components/Settings/cloud/billingUtils";
// TODO: Remove this store import once the ApiKeySetupModal is converted to event-driven
import { useApiKeySetupStore } from "@/store/apiKeySetupStore";
import { trackEvent } from "@/lib/analytics";
import { trackAiConnected, trackAiConnectStarted, trackAiKeyFailed } from "@/lib/aiConnectEvents";
import { getEventBus } from "@/lib/events";
import { useDaemonStatus } from "@/hooks/useDaemonStatus";
import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { capabilities } from "@/services/controlPlane/capabilities";
import { setPendingProvider } from "@/lib/pendingProvider";
import { isTrialStart, type ModelProvider, type StepProps } from "../types";
import { getForcedEligibility } from "../forcedEligibility";
import { formatPrice } from "@/components/Billing/priceFormat";
import {
  describeKeyError,
  describeOnboardingFailure,
  oauthErrorCode,
  reportOnboardingError,
  type OnboardingFailure,
} from "../onboardingErrors";

const PROVIDERS = [
  {
    id: "reliant" as const,
    modelProvider: "reliant_credits" as ModelProvider,
    name: "Reliant credit",
    docsUrl: "",
    keyFormat: "",
    usesOAuth: false as const,
    builtIn: true as const,
  },
  {
    id: "claude" as const,
    modelProvider: "anthropic" as ModelProvider,
    name: "Claude subscription",
    docsUrl: "https://claude.ai",
    keyFormat: "",
    usesOAuth: "claude" as const,
    builtIn: false as const,
  },
  {
    id: "codex" as const,
    modelProvider: "openai" as ModelProvider,
    name: "Codex (ChatGPT)",
    docsUrl: "https://github.com/openai/codex",
    keyFormat: "",
    usesOAuth: "codex" as const,
    builtIn: false as const,
  },
  {
    id: "antigravity" as const,
    modelProvider: "antigravity" as ModelProvider,
    name: "Antigravity",
    docsUrl: "https://antigravity.google",
    keyFormat: "",
    usesOAuth: "antigravity" as const,
    builtIn: false as const,
  },
  {
    id: "copilot" as const,
    modelProvider: "copilot" as ModelProvider,
    name: "GitHub Copilot",
    docsUrl: "https://github.com/settings/copilot",
    keyFormat: "",
    usesOAuth: "copilot" as const,
    builtIn: false as const,
  },
  {
    id: "anthropic" as const,
    modelProvider: "anthropic" as ModelProvider,
    name: "Anthropic API",
    docsUrl: "https://console.anthropic.com/settings/keys",
    keyFormat: "sk-ant-...",
    usesOAuth: false as const,
    builtIn: false as const,
  },
  {
    id: "openai" as const,
    modelProvider: "openai" as ModelProvider,
    name: "OpenAI",
    docsUrl: "https://platform.openai.com/api-keys",
    keyFormat: "sk-...",
    usesOAuth: false as const,
    builtIn: false as const,
  },
  {
    id: "openrouter" as const,
    modelProvider: "openrouter" as ModelProvider,
    name: "OpenRouter",
    docsUrl: "https://openrouter.ai/keys",
    keyFormat: "sk-or-...",
    usesOAuth: false as const,
    builtIn: false as const,
  },
];

type ProviderId = (typeof PROVIDERS)[number]["id"];

/** Shown under a subscription sign-in that this browser cannot complete. */
export const SUBSCRIPTION_NEEDS_LOCAL_HINT =
  "Needs the Reliant desktop app or CLI on your computer";

/**
 * The provider the step opens on: the user's own model, never Reliant credit.
 *
 * The owner's product decision is bring-your-own first. A subscription sign-in
 * (Claude, Codex, Antigravity) runs through a helper on the user's OWN
 * computer, so it is the default only where one exists (the desktop app, or a
 * connected self-hosted machine). Everywhere else — a browser, a cloud user
 * with no machine yet — the default is the Anthropic API-key form, which
 * anyone can finish. Reliant credit stays available but is never preselected.
 */
export function defaultProviderFor(context: {
  localMachineConnected: boolean;
}): ProviderId {
  return context.localMachineConnected ? "claude" : "anthropic";
}

const SUBSCRIPTION_IDS: readonly ProviderId[] = ["claude", "codex", "antigravity", "copilot"];
const API_KEY_IDS: readonly ProviderId[] = ["anthropic", "openai", "openrouter"];

/**
 * Tile order: bring-your-own first, Reliant credit last. Where a local helper
 * exists the subscriptions lead (free, and they work); otherwise the API keys
 * do, because those are what the user can complete.
 */
export function orderedProviderIds(localMachineConnected: boolean): ProviderId[] {
  return localMachineConnected
    ? [...SUBSCRIPTION_IDS, ...API_KEY_IDS, "reliant"]
    : [...API_KEY_IDS, ...SUBSCRIPTION_IDS, "reliant"];
}

export function ModelStep({ plan, updatePlan, onNext }: StepProps) {
  const codexOAuth = useCodexOAuth();
  const claudeOAuth = useClaudeOAuth();
  const antigravityOAuth = useAntigravityOAuth();
  const copilotOAuth = useCopilotOAuth();

  // Keyed by provider id — see lib/oauth-providers for why the ternary this
  // replaces silently ran Codex's flow for any non-Claude redirect provider.
  const redirectOAuthFlows: Record<
    RedirectOAuthProvider,
    ReturnType<typeof useClaudeOAuth>
  > = {
    claude: claudeOAuth,
    codex: codexOAuth,
    antigravity: antigravityOAuth,
  };
  // getIsDev() is deliberately NOT an input here. It used to force this step
  // into its "eligible" branch in dev, which meant a dev build claimed "you
  // have credit available" against an empty wallet AND hid the coupon field
  // behind that claim — the exact state the coupon flow exists to rescue. Dev
  // now sees what the server reports; getForcedEligibility() is the escape
  // hatch for exercising either branch on purpose.
  const forcedEligibility = getForcedEligibility();

  // A subscription sign-in works only with a helper on this computer. The
  // desktop app always has one; in a browser, a connected self-hosted machine
  // is the signal that one may exist. Anything else, and the tile says what it
  // needs rather than letting the user find out from a failing panel.
  const isDesktop = typeof window !== "undefined" && !!window.electronAPI;
  const { daemons } = useDaemonStatus();
  const localMachineConnected =
    isDesktop ||
    daemons.some(
      (d) => d.status === DaemonStatus.ACTIVE && d.daemonType === "self_hosted",
    );
  const orderedProviders = orderedProviderIds(localMachineConnected).map(
    (id) => PROVIDERS.find((item) => item.id === id)!,
  );

  // What the user can finish where they are — see defaultProviderFor. Read once,
  // at mount, so the default never swaps under a user who has not touched it.
  //
  // A default SELECTION only. `plan.modelProvider` is deliberately NOT written
  // here, and this does not advance the step: `deriveStep` routes on that
  // field, so writing it on mount would skip the very step this default is
  // meant to make easy to answer. The user still chooses.
  const [selectedProvider, setSelectedProvider] = useState<ProviderId>(() =>
    defaultProviderFor({ localMachineConnected }),
  );
  const [apiKey, setApiKey] = useState("");
  const [showKey, setShowKey] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [validationResult, setValidationResult] = useState<{
    valid: boolean;
    message: string;
    /** Set on a failure; rendered as data-error-code (see onboardingErrors). */
    code?: OnboardingFailure["code"];
  } | null>(null);

  // Every failure this step shows goes through here, so the banner and the
  // session timeline carry the same opaque code. Replay masks the message.
  const showFailure = useCallback(
    (failure: OnboardingFailure) => {
      setValidationResult({ valid: false, ...failure });
      reportOnboardingError("model", failure.code, selectedProvider);
    },
    [selectedProvider],
  );

  const provider = useMemo(
    () => PROVIDERS.find((item) => item.id === selectedProvider)!,
    [selectedProvider],
  );

  // Only probe the localhost OAuth helper once the user selects a redirect-based
  // OAuth provider (the OAuthHelperPanel is shown) — never proactively on mount.
  // Copilot uses the device flow and needs no local helper.
  const oauthAvailability = useOAuthAvailability({
    enabled: isRedirectOAuthProvider(provider.usesOAuth),
  });

  const validateKeyMutation = useValidateProviderAPIKey();

  const saveKeyMutation = useAddProviderAPIKey(addProviderApiKeyRefresh);

  const saving = saveKeyMutation.isPending;

  // Wallet balance still decides what this step SAYS — managed Reliant draws
  // on the org wallet and the LLM proxy rejects a zero balance outright — but
  // it no longer decides whether the user may proceed.
  //
  // THE INVERSION: this used to block. "Start with Reliant" was `disabled` on
  // an empty wallet and `finishOnboarding` refused the choice outright, because
  // committing `reliant_credits` unfunded sent the user into the app to fail on
  // their first message. That was the right call while the only remedy was a
  // link out to /settings/billing — blocking beat stranding. Now that a
  // checkout step exists inside the flow, blocking IS the stranding: the user
  // is refused at the one screen that could have taken their money. So the
  // choice is recorded, and `deriveStep` routes an unfunded wallet to
  // `checkout`, which is where the wallet gets funded.
  //
  // Compute eligibility (useCloudEligibility) is deliberately NOT consulted
  // here. It answers "may this account run a cloud machine" — a different
  // product, bought separately. Gating model access on it denied LLM credit to
  // anyone without compute minutes, the same category error as granting
  // compute because someone had LLM credit.
  const walletQ = useWalletOverview();
  const walletLoading = forcedEligibility == null && walletQ.isLoading;
  const balanceNanos = walletQ.data?.wallet?.balanceUsdNanos;
  const hasFunds = balanceNanos != null && BigInt(balanceNanos) > 0n;
  const creditsAvailable =
    forcedEligibility === "eligible" ||
    (forcedEligibility == null && hasFunds);

  /**
   * How much credit to buy — asked HERE, where the user is choosing Reliant's
   * models, and not on the payment screen.
   *
   * The default is the smallest preset that buys a meaningful amount of work
   * rather than the smallest one Stripe will accept.
   */
  const creditCents = plan.aiCreditCents ?? TOPUP_PRESETS_CENTS[1];

  /**
   * A coupon field on this step, and why its absence was the bug.
   *
   * This step deliberately had no coupon field: everything that moved money
   * lived on the checkout step, and an unfunded user was "not stranded"
   * because derivation routed them there. That reasoning holds for a CARD. It
   * does not hold for a COUPON, because a coupon is how a leg gets cleared
   * WITHOUT paying — and the only place to redeem one was the screen that
   * exists to collect a card.
   *
   * So a user holding codes for both legs still had to walk onto the payment
   * screen and look at a card form to redeem the second one. The owner's
   * stated priority is that such a user never sees a card at all. Redeeming
   * here is what makes that true: both legs settle while the user is still
   * DECIDING, `requiresPayment` returns nothing owed, and the checkout step is
   * never derived.
   *
   * It settles nothing by itself. Redemption refetches the wallet, and the
   * wallet balance is the same server fact `requiresPayment` reads — so the
   * entitlement still comes from the server, exactly as it does on the
   * checkout step.
   */
  const walletRefetch = walletQ.refetch;

  const finishOnboarding = useCallback(
    async (modelProvider: ModelProvider) => {
      if (!plan.compute) {
        setError("Choose where Reliant should run before finishing setup.");
        reportOnboardingError("model", "compute_missing");
        return;
      }

      // NOTE: there is deliberately NO `!hasFunds` refusal here any more.
      //
      // An unfunded wallet is not a reason to reject the choice; it is the
      // reason the checkout step exists. `deriveStep` reads the same wallet
      // balance this step does and routes an unfunded `reliant_credits` plan
      // to `checkout`, so the user who lands in the app has necessarily paid.
      // Refusing here would only stop them reaching the screen that fixes it.
      setError(null);
      trackEvent("onboarding_model_selected", { provider: modelProvider });
      await updatePlan({
        modelProvider,
        // Carried forward so the checkout summary bills what was chosen here
        // rather than re-asking.
        //
        // Written only when credit is actually being BOUGHT: another provider
        // owes nothing, and a funded wallet has nothing left to buy. In both
        // cases an amount would describe a purchase that is not happening —
        // and the amount is offered on screen under exactly this condition, so
        // recording one the user was never shown would be inventing a choice.
        aiCreditCents:
          modelProvider === "reliant_credits" && !creditsAvailable
            ? creditCents
            : undefined,
      });
      onNext();
    },
    [creditCents, creditsAvailable, onNext, plan, updatePlan],
  );

  // Whether a redirect sign-in is in flight, read from the hook that owns it.
  const oauthRunning = isRedirectOAuthProvider(provider.usesOAuth)
    ? resolveOAuthFlow(redirectOAuthFlows, provider.usesOAuth).isRunning
    : false;

  // Abandon an in-flight sign-in. The hooks report an aborted run as
  // `cancelled`, which handleConnectOAuth already declines to surface as an
  // error, so stopping deliberately leaves no banner behind.
  const handleCancelOAuth = useCallback(() => {
    if (!isRedirectOAuthProvider(provider.usesOAuth)) return;
    resolveOAuthFlow(redirectOAuthFlows, provider.usesOAuth).cancel();
    setValidationResult(null);
  }, [provider.usesOAuth, claudeOAuth, codexOAuth, antigravityOAuth]);

  const handleConnectOAuth = useCallback(async () => {
    if (!isRedirectOAuthProvider(provider.usesOAuth)) return;
    setError(null);
    setValidationResult(null);

    const oauthHook = resolveOAuthFlow(redirectOAuthFlows, provider.usesOAuth);
    try {
      const result = await oauthHook.start();
      if (!result.ok) {
        // A cancellation is not something to report. Clicking Connect a second
        // time aborts the first attempt, and showing its result would put a red
        // banner on screen for the very click that is currently succeeding —
        // the second flow is still running when this returns.
        //
        // Also covers the panel unmounting mid-flow and the user closing the
        // provider tab: in all three the user either already knows, or is
        // actively doing the thing that replaces it.
        if (result.errorCode !== "cancelled") {
          showFailure({
            code: oauthErrorCode(result.errorCode),
            message: result.message,
          });
        }
        return;
      }

      // TODO: Remove once ApiKeySetupModal is event-driven
      useApiKeySetupStore.setState({
        hasApiKey: true,
        showModal: false,
        hasChecked: true,
      });
      const { useGlobalDataStore } = await import("@/store/globalDataStore");
      await useGlobalDataStore.getState().refetchModels();
      getEventBus().emit("api-key:saved", { provider: provider.modelProvider });
      await finishOnboarding(provider.modelProvider);
    } catch (err) {
      showFailure({
        code: "oauth_exception",
        message: describeOnboardingFailure(err, "Sign-in didn't finish. Try again."),
      });
    }
  }, [
    claudeOAuth,
    codexOAuth,
    antigravityOAuth,
    finishOnboarding,
    provider,
    showFailure,
  ]);

  // GitHub Copilot uses the device-authorization flow (device code → poll),
  // driven by the shared CopilotDevicePanel. The panel surfaces its own
  // in-progress / error UI; this only advances onboarding on success.
  const handleConnectCopilot = useCallback(async () => {
    setError(null);
    setValidationResult(null);

    const result = await copilotOAuth.start();
    if (!result.ok) {
      // The device panel surfaces the error message from the hook.
      return;
    }

    // TODO: Remove once ApiKeySetupModal is event-driven
    useApiKeySetupStore.setState({
      hasApiKey: true,
      showModal: false,
      hasChecked: true,
    });
    const { useGlobalDataStore } = await import("@/store/globalDataStore");
    await useGlobalDataStore.getState().refetchModels();
    getEventBus().emit("api-key:saved", { provider: "copilot" });
    await finishOnboarding(provider.modelProvider);
  }, [copilotOAuth, finishOnboarding, provider]);

  // Choose a subscription sign-in now and finish it later. The sign-in runs on
  // the user's own computer, and a cloud user reaches this step before any
  // machine exists, so refusing to continue would strand them. The choice is
  // recorded as a per-user setting and the first chat offers to finish it
  // (components/OnboardingFlow/PendingProviderBanner). Nothing is stored on a
  // daemon, so no backend support is involved.
  const [deferring, setDeferring] = useState(false);
  const handleDeferSubscription = useCallback(async () => {
    if (!isRedirectOAuthProvider(provider.usesOAuth)) return;
    setDeferring(true);
    setError(null);
    try {
      await setPendingProvider(provider.usesOAuth);
      trackEvent("onboarding_provider_deferred", { provider: provider.id });
      await finishOnboarding(provider.modelProvider);
    } catch (err) {
      setError(describeOnboardingFailure(err, "Could not save your choice. Please try again."));
    } finally {
      setDeferring(false);
    }
  }, [finishOnboarding, provider]);

  const handleSaveKey = useCallback(async () => {
    if (!apiKey.trim() || provider.usesOAuth) return;
    setError(null);
    setValidationResult(null);
    trackAiConnectStarted(selectedProvider, "key");
    let saved = false;

    try {
      const validation = await validateKeyMutation.mutateAsync({
        provider: selectedProvider,
        apiKey: apiKey.trim(),
      });
      if (!validation.valid) {
        trackAiKeyFailed(selectedProvider, validation.message || "Invalid API key");
        showFailure(
          describeKeyError(
            validation.message || "Invalid API key",
            selectedProvider,
          ),
        );
        return;
      }

      await saveKeyMutation.mutateAsync({
        provider: selectedProvider,
        apiKey: apiKey.trim(),
      });
      saved = true;
      trackAiConnected(selectedProvider, "key");

      // TODO: Remove once ApiKeySetupModal is event-driven
      useApiKeySetupStore.setState({
        hasApiKey: true,
        showModal: false,
        hasChecked: true,
      });
      const { useGlobalDataStore } = await import("@/store/globalDataStore");
      await useGlobalDataStore.getState().refetchModels();
      getEventBus().emit("api-key:saved", { provider: selectedProvider });
      logger.info("[OnboardingModelStep] Saved API key", {
        provider: selectedProvider,
      });
      await finishOnboarding(provider.modelProvider);
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      if (!saved) trackAiKeyFailed(selectedProvider, message);
      showFailure(describeKeyError(message, selectedProvider));
    }
  }, [
    apiKey,
    finishOnboarding,
    provider,
    saveKeyMutation,
    selectedProvider,
    showFailure,
    validateKeyMutation,
  ]);


  return (
    <div className="space-y-6">
      <div className="space-y-2 text-center">
        <h2 className="text-2xl font-semibold tracking-tight text-foreground">
          Which AI should Reliant use?
        </h2>
        {isTrialStart(plan) && !walletLoading && !creditsAvailable ? (
          <p
            role="status"
            data-testid="model-step-trial-no-credit"
            className="mx-auto max-w-[52ch] rounded-lg border border-border/60 bg-background px-4 py-3 text-sm text-foreground"
          >
            Your free trial has no AI credit to use right now. Connect your own AI account to
            start chatting. An API key works here in your browser.
          </p>
        ) : (
          <p className="mx-auto max-w-[52ch] text-sm leading-relaxed text-muted-foreground">
            {localMachineConnected
              ? "Use the model you already pay for: sign in with your Claude, ChatGPT or Copilot subscription, or paste an API key."
              : "Bring your own model: paste an API key, or use a Claude or ChatGPT subscription. A subscription signs in from the Reliant desktop app or CLI on your computer, so you can pick it now and connect it once that is running."}
          </p>
        )}
      </div>

      <div className="space-y-3">
        <div className="space-y-4 rounded-xl border border-border/60 bg-background p-4">
          <div className="flex items-start gap-3">
            <KeyRound className="mt-0.5 h-4 w-4 text-primary-ink" />
            <div>
              <h3 className="text-sm font-medium text-foreground">
                Choose a provider
              </h3>
              <p className="mt-0.5 text-xs text-muted-foreground">
                Paste an API key or use a subscription you already pay for.
                Reliant credit is there too, below, if you would rather not.
              </p>
            </div>
          </div>

          {/* One column on a phone: two 150px tiles squeezed each name onto
              two lines and the subscription hint onto four. */}
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2" data-testid="onboarding-provider-grid">
            {orderedProviders.map((item) => {
              const needsLocalHelper =
                isRedirectOAuthProvider(item.usesOAuth) && !localMachineConnected;
              const hintId = `onboarding-provider-hint-${item.id}`;
              return (
                <button
                  key={item.id}
                  type="button"
                  // The name stays the provider's; the hint is a description,
                  // so a screen reader announces it without renaming the tile.
                  aria-label={item.name}
                  aria-describedby={needsLocalHelper ? hintId : undefined}
                  onClick={() => {
                    setSelectedProvider(item.id);
                    setValidationResult(null);
                    setError(null);
                    // Abort/clear any prior Copilot device flow when switching.
                    copilotOAuth.reset();
                  }}
                  className={cn(
                    "flex items-center gap-2.5 rounded-lg border px-3 py-2 text-left transition-colors",
                    item.id === selectedProvider
                      ? "border-primary bg-primary/10 ring-2 ring-primary/20"
                      : item.id === "reliant"
                        ? "border-dashed border-border/40 bg-transparent text-muted-foreground hover:bg-muted/40"
                        : "border-border/40 bg-background hover:bg-muted/60",
                  )}
                >
                  <ProviderLogo provider={item.id} size="lg" />
                  <span className="block min-w-0">
                    <span
                      className={cn(
                        "block text-sm font-medium",
                        item.id === "reliant" && item.id !== selectedProvider
                          ? "text-muted-foreground"
                          : "text-foreground",
                      )}
                    >
                      {item.name}
                    </span>
                    {needsLocalHelper && (
                      <span
                        id={hintId}
                        className="block text-meta leading-snug text-muted-foreground"
                      >
                        {SUBSCRIPTION_NEEDS_LOCAL_HINT}
                      </span>
                    )}
                  </span>
                </button>
              );
            })}
          </div>

          {provider.builtIn ? (
            <div className="space-y-3 rounded-lg border border-border/40 bg-background/70 p-4">
              <p className="text-sm font-medium text-foreground">
                Use Reliant&apos;s model routing
              </p>
              {walletLoading ? (
                <div className="flex items-center gap-2 text-xs text-muted-foreground">
                  <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  Checking credit availability...
                </div>
              ) : creditsAvailable ? (
                <p className="text-xs leading-relaxed text-muted-foreground">
                  You have credit available &mdash; no API key needed.
                </p>
              ) : (
                <p className="text-xs leading-relaxed text-muted-foreground">
                  No API key needed — pick how much credit to start with. If you
                  have your own key or a Claude, ChatGPT or Copilot
                  subscription, choose it above and there is nothing to buy.
                </p>
              )}

              {/* The amount, and the coupon, on the step that asks the
                  question — with no card. The card is collected once, at the
                  end, for everything still owed. Both are hidden once the
                  wallet is funded: there is nothing left to buy, and offering
                  an amount would invite a purchase the user does not need. */}
              {!walletLoading && !creditsAvailable && (
                <div className="space-y-4">
                  <div className="space-y-2">
                    <h4 className="text-xs font-medium text-muted-foreground">
                      How much credit?
                    </h4>
                    <CreditAmountPicker
                      value={creditCents}
                      onChange={(cents) =>
                        void updatePlan({ aiCreditCents: cents })
                      }
                    />
                    <p className="text-xs leading-relaxed text-muted-foreground">
                      Credit pays for Reliant&apos;s models as you use them. It
                      never expires, and there is no subscription.
                    </p>
                  </div>

                  <div className="space-y-2 border-t border-border/40 pt-3">
                    <p className="text-xs text-muted-foreground">
                      Have a coupon? Redeem it here. If it covers the full amount,
                      no card is needed.
                    </p>
                    <RedeemCouponForm
                      variant="collapsed"
                      size="sm"
                      // A redemption REFETCHES the wallet and acts no further.
                      // Enough credit makes `requiresPayment` false and the
                      // checkout step simply never appears — which is how a
                      // user holding both codes reaches the end of onboarding
                      // without ever seeing a card form.
                      onRedeemed={() => void walletRefetch()}
                    />
                  </div>
                </div>
              )}

              <button
                type="button"
                onClick={() => finishOnboarding("reliant_credits")}
                // Disabled ONLY while saving. An unfunded wallet no longer
                // disables it: that was a dead end wearing a `title` attribute
                // that apologised for itself. The user proceeds and pays.
                disabled={saving}
                className={cn(
                  "inline-flex w-full items-center justify-center gap-2 rounded-lg py-2.5 text-sm font-semibold transition-colors",
                  saving
                    ? "cursor-not-allowed bg-muted text-muted-foreground"
                    : "bg-primary text-primary-foreground hover:bg-primary/90",
                )}
              >
                {saving && <Loader2 className="h-4 w-4 animate-spin" />}
                {walletLoading || creditsAvailable
                  ? "Start with Reliant"
                  : `Continue with ${formatPrice(creditCents)} credit`}
              </button>
            </div>
          ) : provider.usesOAuth === "copilot" ? (
            <CopilotDevicePanel
              oauth={copilotOAuth}
              onStart={handleConnectCopilot}
            />
          ) : provider.usesOAuth ? (
            <OAuthHelperPanel
              providerName={provider.name}
              available={oauthAvailability.available}
              loading={oauthAvailability.loading}
              onRetry={oauthAvailability.recheck}
              problem={oauthAvailability.problem}
              stopped={oauthAvailability.stopped}
              unverified={oauthAvailability.unverified}
              alternative={{
                label: "Use an API key instead",
                onClick: () => setSelectedProvider("anthropic"),
              }}
              secondaryAlternative={
                capabilities.managedCredits
                  ? {
                      label: "or use Reliant credit",
                      onClick: () => setSelectedProvider("reliant"),
                    }
                  : undefined
              }
              later={
                isRedirectOAuthProvider(provider.usesOAuth)
                  ? {
                      label: `Continue, and connect ${provider.name} later`,
                      busy: saving || deferring,
                      onClick: () => void handleDeferSubscription(),
                    }
                  : undefined
              }
              onConnect={handleConnectOAuth}
              // The OAuth flow's own state. This was previously wired to
              // validateKeyMutation.isPending, which no OAuth path ever sets,
              // so the spinner never ran during a redirect sign-in and the
              // button stayed clickable throughout — a second click aborted
              // the attempt already in progress.
              connecting={oauthRunning}
              onCancel={handleCancelOAuth}
              connectLabel={`Connect ${provider.name}`}
              buttonAlign="stretch"
              size="compact"
            />
          ) : (
            <div className="space-y-3 rounded-lg border border-border/40 bg-background/70 p-4">
              <div className="flex items-center justify-between">
                <label
                  htmlFor="onboarding-llm-key-input"
                  className="text-xs text-muted-foreground"
                >
                  API key
                </label>
                <a
                  href={provider.docsUrl}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
                >
                  Get a key <ExternalLink className="h-3.5 w-3.5" />
                </a>
              </div>
              <div className="relative">
                <input
                  id="onboarding-llm-key-input"
                  type={showKey ? "text" : "password"}
                  value={apiKey}
                  onChange={(event) => setApiKey(event.target.value)}
                  placeholder={provider.keyFormat || "Enter your API key"}
                  className={cn(
                    "w-full rounded-lg border border-border/40 bg-background px-3 py-2.5 pr-10 font-mono text-sm text-foreground transition-colors placeholder:text-muted-foreground/50",
                    "focus:border-primary/50 focus:outline-none focus:ring-2 focus:ring-ring",
                  )}
                />
                <button
                  type="button"
                  onClick={() => setShowKey((value) => !value)}
                  className="absolute right-2 top-1/2 -translate-y-1/2 rounded p-1 text-muted-foreground hover:text-foreground"
                  aria-label={showKey ? "Hide API key" : "Show API key"}
                >
                  {showKey ? (
                    <EyeOff className="h-4 w-4" />
                  ) : (
                    <Eye className="h-4 w-4" />
                  )}
                </button>
              </div>
              <button
                type="button"
                onClick={handleSaveKey}
                disabled={!apiKey.trim() || saving}
                className={cn(
                  "inline-flex w-full items-center justify-center gap-2 rounded-lg py-2.5 text-sm font-semibold transition-colors",
                  apiKey.trim() && !saving
                    ? "bg-primary text-primary-foreground hover:bg-primary/90"
                    : "cursor-not-allowed bg-muted text-muted-foreground",
                )}
              >
                {saving && <Loader2 className="h-4 w-4 animate-spin" />}
                Save key and start
              </button>
            </div>
          )}
        </div>
      </div>

      {validationResult && (
        <div
          data-error-code={validationResult.code}
          // Status is the icon and its ink, never a tinted card (web-styling).
          className="flex items-center gap-2 rounded-md border border-border p-3 text-sm text-foreground"
        >
          {validationResult.valid ? (
            <CheckCircle2 className="h-4 w-4 shrink-0 text-success-ink" />
          ) : (
            <XCircle className="h-4 w-4 shrink-0 text-destructive-ink" />
          )}
          {validationResult.message}
        </div>
      )}

      {error && <p className="text-center text-xs text-destructive-ink">{error}</p>}
    </div>
  );
}

