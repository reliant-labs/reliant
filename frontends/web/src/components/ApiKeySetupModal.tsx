import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ExternalLink,
  Eye,
  EyeOff,
  CheckCircle2,
  XCircle,
} from "lucide-react";
import Modal from "./forge-ui/modal";
import { addProviderApiKey } from "../hooks/provider-account-queries";
import { trackAiConnected, trackAiConnectStarted, trackAiKeyFailed } from "../lib/aiConnectEvents";
import { useValidateProviderAPIKey } from "../hooks/settings-service-hooks_gen";
import { useApiKeySetupStore } from "../store/apiKeySetupStore";
import { cn } from "../lib/utils";
import { logger } from "../lib/logger";
import {
  useCodexOAuth,
  useClaudeOAuth,
  useAntigravityOAuth,
  useCopilotOAuth,
  useOAuthAvailability,
} from "../hooks";
import { OAuthHelperPanel } from "./OAuthHelperPanel";
import { CopilotDevicePanel } from "./CopilotDevicePanel";
import { ProviderLogo } from "./icons/ProviderLogo";
import { SERVICE_ACCOUNTS_URL, ServiceAccountKeyField } from "./Settings/providers/ServiceAccountKeyField";
import { usesServiceAccountKey } from "./Settings/providers/providerCatalog";
import { serviceAccountKeyError, vertexErrorMessage } from "../lib/serviceAccountKey";
import { getEventBus } from "../lib/events";
import {
  REDIRECT_OAUTH_DISPLAY_NAMES,
  isRedirectOAuthProvider,
  resolveOAuthFlow,
  type RedirectOAuthProvider,
} from "../lib/oauth-providers";

const PROVIDERS = [
  {
    id: "claude" as const,
    name: "Claude subscription",
    docsUrl: "https://claude.ai",
    keyFormat: "",
    usesOAuth: "claude" as const,
  },
  {
    id: "codex" as const,
    name: "Codex (ChatGPT)",
    docsUrl: "https://github.com/openai/codex",
    keyFormat: "",
    usesOAuth: "codex" as const,
  },
  {
    id: "antigravity" as const,
    name: "Antigravity",
    docsUrl: "https://antigravity.google",
    keyFormat: "",
    usesOAuth: "antigravity" as const,
  },
  {
    id: "copilot" as const,
    name: "GitHub Copilot",
    docsUrl: "https://github.com/settings/copilot",
    keyFormat: "",
    usesOAuth: "copilot" as const,
  },
  {
    id: "anthropic" as const,
    name: "Anthropic API",
    docsUrl: "https://console.anthropic.com/settings/keys",
    keyFormat: "sk-ant-...",
    usesOAuth: false as const,
  },
  {
    id: "openai" as const,
    name: "OpenAI",
    docsUrl: "https://platform.openai.com/api-keys",
    keyFormat: "sk-...",
    usesOAuth: false as const,
  },
  {
    id: "gemini" as const,
    name: "Google Gemini",
    docsUrl: "https://makersuite.google.com/app/apikey",
    keyFormat: "AIza...",
    usesOAuth: false as const,
  },
  {
    id: "vertexai" as const,
    name: "Vertex AI",
    docsUrl: SERVICE_ACCOUNTS_URL,
    keyFormat: "",
    usesOAuth: false as const,
  },
  {
    id: "openrouter" as const,
    name: "OpenRouter",
    docsUrl: "https://openrouter.ai/keys",
    keyFormat: "sk-or-...",
    usesOAuth: false as const,
  },
];



type ProviderId = (typeof PROVIDERS)[number]["id"];

/**
 * The API-key provider offered beside a browser sign-in that needs the local
 * helper: the same models, with no helper and no machine.
 */
const API_KEY_ALTERNATIVE: Partial<Record<ProviderId, ProviderId>> = {
  claude: "anthropic",
  codex: "openai",
};

function parseErrorMessage(errorText: string, provider: string): string {
  const lowerError = (errorText || "").toLowerCase();

  // The server names what is wrong with a service-account key; show its sentence.
  if (provider === "vertexai") return vertexErrorMessage(errorText || "");

  if (provider === "openrouter") {
    if (lowerError.includes("no endpoints found matching your data policy")) {
      return "No models available with your current data policy.";
    }
  }

  if (
    lowerError.includes("unauthorized") ||
    lowerError.includes("401") ||
    lowerError.includes("invalid")
  ) {
    return "Invalid API key. Please check your credentials.";
  }

  if (lowerError.includes("rate limit") || lowerError.includes("429")) {
    return "Rate limit exceeded. Please wait and try again.";
  }

  if (lowerError.includes("quota") || lowerError.includes("billing")) {
    return "Account issue. Check your billing or quota.";
  }

  return errorText || "Validation failed. Please check your API key.";
}

export interface ApiKeySetupModalProps {
  /**
   * When provided, the modal is driven by the parent (ModalLayer in production).
   * When omitted, the modal falls back to reading the legacy
   * `useApiKeySetupStore.showModal` flag so external tests / standalone usage
   * keep working through the migration window.
   */
  isOpen?: boolean;
  onClose?: () => void;
  /** The provider the dialog opens on (a prompt to finish a sign-in the user chose earlier). */
  initialProvider?: ProviderId;
}

export function ApiKeySetupModal({ isOpen, onClose, initialProvider }: ApiKeySetupModalProps = {}) {
  const legacyShowModal = useApiKeySetupStore((s) => s.showModal);
  const dismissModal = useApiKeySetupStore((s) => s.dismissModal);

  // Parent control takes precedence; otherwise honor the legacy store flag.
  const showModal = isOpen ?? legacyShowModal;
  const handleDismiss = useCallback(
    (permanent: boolean) => {
      // Persist "don't ask again" via the legacy store regardless of caller.
      dismissModal(permanent);
      onClose?.();
    },
    [dismissModal, onClose]
  );

  const [selectedProvider, setSelectedProvider] = useState<ProviderId>(
    initialProvider ?? "claude"
  );
  const [apiKey, setApiKey] = useState("");
  const [showKey, setShowKey] = useState(false);
  // Why the pasted service-account key file cannot work (Vertex AI only), checked before any call.
  const [keyFileError, setKeyFileError] = useState<string | null>(null);
  const [validationResult, setValidationResult] = useState<{
    valid: boolean;
    message: string;
  } | null>(null);
  const [isValidating, setIsValidating] = useState(false);
  const [isSaving, setIsSaving] = useState(false);
  const { mutateAsync: validateProviderAPIKey } = useValidateProviderAPIKey();
  const codexOAuth = useCodexOAuth();
  const claudeOAuth = useClaudeOAuth();
  const antigravityOAuth = useAntigravityOAuth();
  const copilotOAuth = useCopilotOAuth();

  // One entry per redirect provider, keyed by the same union the provider
  // table's `usesOAuth` carries. This replaces
  // `oauthType === "claude" ? claudeOAuth : codexOAuth`, which silently ran
  // the Codex flow for anything that was not Claude — so Antigravity would
  // have connected a ChatGPT account with no error anywhere. Typing the map as
  // Record<RedirectOAuthProvider, …> makes a missing provider a compile error.
  const redirectOAuthFlows: Record<
    RedirectOAuthProvider,
    ReturnType<typeof useClaudeOAuth>
  > = {
    claude: claudeOAuth,
    codex: codexOAuth,
    antigravity: antigravityOAuth,
  };

  const provider = useMemo(
    () => PROVIDERS.find((p) => p.id === selectedProvider)!,
    [selectedProvider]
  );

  // Only probe the localhost OAuth helper while the redirect-based OAuth panel
  // is actually on screen (modal open + a redirect provider selected) — never
  // proactively on mount, which would trip Chrome's Local Network Access
  // prompt. Copilot uses the device flow and needs no local helper.
  const usesLocalHelper = isRedirectOAuthProvider(provider.usesOAuth);
  const oauthAvailability = useOAuthAvailability({
    enabled: showModal && usesLocalHelper,
  });

  useEffect(() => {
    if (!showModal) {
      codexOAuth.cancel();
      claudeOAuth.cancel();
      antigravityOAuth.cancel();
      copilotOAuth.reset();
      setApiKey("");
      setKeyFileError(null);
      setValidationResult(null);
      setIsValidating(false);
      setIsSaving(false);
      setShowKey(false);
      setSelectedProvider("claude");
    }
  }, [showModal, codexOAuth, claudeOAuth, antigravityOAuth, copilotOAuth]);

  const handleConnectOAuth = useCallback(async (oauthType: RedirectOAuthProvider) => {
    setIsValidating(true);
    setValidationResult(null);

    const oauthHook = resolveOAuthFlow(redirectOAuthFlows, oauthType);
    const displayName = REDIRECT_OAUTH_DISPLAY_NAMES[oauthType];

    try {
      const result = await oauthHook.start();
      if (!result.ok) {
        // Cancelled is not a failure to report — clicking Connect again aborts
        // the previous attempt, and the second one is still running. See
        // lib/oauth-abort.
        if (result.errorCode !== "cancelled") {
          setValidationResult({ valid: false, message: result.message });
        }
        return false;
      }

      setValidationResult({ valid: true, message: result.message || `Connected to ${displayName} successfully!` });

      // Mark store as having a key and close modal
      useApiKeySetupStore.setState({ hasApiKey: true, showModal: false });
      onClose?.();

      // Refetch models
      const { useGlobalDataStore } = await import("../store/globalDataStore");
      await useGlobalDataStore.getState().refetchModels();
      getEventBus().emit("api-key:saved", { provider: oauthType });
      return true;
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setValidationResult({ valid: false, message: msg });
      return false;
    } finally {
      setIsValidating(false);
    }
  }, [codexOAuth, claudeOAuth, antigravityOAuth, onClose]);

  // Abandon an in-flight redirect sign-in. Aborting the hook's controller
  // rejects the pending wait, which `runAntigravityOAuthFlow` and its siblings
  // classify as `cancelled` — so no error banner appears for a deliberate stop
  // — and releases the loopback port rather than leaving it bound until the
  // receiver's timeout.
  const handleCancelOAuth = useCallback(() => {
    if (!isRedirectOAuthProvider(provider.usesOAuth)) return;
    resolveOAuthFlow(redirectOAuthFlows, provider.usesOAuth).cancel();
    setIsValidating(false);
    setValidationResult(null);
  }, [provider.usesOAuth, codexOAuth, claudeOAuth, antigravityOAuth]);

  // Device-flow login for GitHub Copilot. The visible user-code panel is driven
  // reactively by `copilotOAuth` state; this only handles the terminal success
  // (close + refetch) and error paths.
  const handleConnectCopilot = useCallback(async () => {
    setValidationResult(null);
    const result = await copilotOAuth.start();
    if (!result.ok) {
      // The device panel surfaces the error message from the hook.
      return false;
    }

    // Mark store as having a key and close modal
    useApiKeySetupStore.setState({ hasApiKey: true, showModal: false });
    onClose?.();

    // Refetch models
    const { useGlobalDataStore } = await import("../store/globalDataStore");
    await useGlobalDataStore.getState().refetchModels();
    getEventBus().emit("api-key:saved", { provider: "copilot" });
    return true;
  }, [copilotOAuth, onClose]);

  // Handle provider selection only; OAuth starts from explicit button click.
  const handleProviderSelect = useCallback((providerId: ProviderId) => {
    setSelectedProvider(providerId);
    setValidationResult(null);
    setKeyFileError(null);
    copilotOAuth.reset();
  }, [copilotOAuth]);

  const serviceAccount = usesServiceAccountKey(selectedProvider);

  // A service-account key file is checked here first, so a paste that cannot
  // work (half a file, a gcloud login) is named before a round trip.
  const keyFileOk = useCallback(() => {
    if (!serviceAccount) return true;
    const error = serviceAccountKeyError(apiKey);
    setKeyFileError(error);
    return error === null;
  }, [serviceAccount, apiKey]);

  const handleValidate = useCallback(async () => {
    // Copilot uses the device flow with its own dedicated panel/handler.
    if (provider.usesOAuth === "copilot") {
      await handleConnectCopilot();
      return;
    }

    // For redirect-based OAuth providers, use the dedicated handler
    if (isRedirectOAuthProvider(provider.usesOAuth)) {
      await handleConnectOAuth(provider.usesOAuth);
      return;
    }

    if (!keyFileOk()) return;
    if (!apiKey.trim()) {
      setValidationResult({ valid: false, message: "Please enter an API key." });
      return;
    }

    setIsValidating(true);
    setValidationResult(null);

    try {
      const result = await validateProviderAPIKey({
        provider: selectedProvider,
        apiKey: apiKey.trim(),
      });

      if (result.valid) {
        setValidationResult({ valid: true, message: "API key looks valid." });
      } else {
        setValidationResult({
          valid: false,
          message: parseErrorMessage(result.message || "Invalid API key", selectedProvider),
        });
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setValidationResult({
        valid: false,
        message: parseErrorMessage(msg, selectedProvider),
      });
    } finally {
      setIsValidating(false);
    }
  }, [apiKey, selectedProvider, provider.usesOAuth, handleConnectOAuth, handleConnectCopilot, validateProviderAPIKey, keyFileOk]);

  const handleSave = useCallback(async () => {
    if (!keyFileOk()) return;
    if (!apiKey.trim()) {
      setValidationResult({ valid: false, message: "Please enter an API key." });
      return;
    }

    setIsSaving(true);
    setValidationResult(null);
    trackAiConnectStarted(selectedProvider, "key");
    let saved = false;

    try {
      // Validate first (server-side) to avoid saving obviously bad keys.
      const validation = await validateProviderAPIKey({
        provider: selectedProvider,
        apiKey: apiKey.trim(),
      });

      if (!validation.valid) {
        trackAiKeyFailed(selectedProvider, validation.message || "Invalid API key");
        setValidationResult({
          valid: false,
          message: parseErrorMessage(
            validation.message || "Invalid API key",
            selectedProvider
          ),
        });
        return;
      }

      await addProviderApiKey(selectedProvider, apiKey.trim());
      saved = true;
      trackAiConnected(selectedProvider, "key");

      // Mark store as having a key so other ensure() calls stop prompting.
      useApiKeySetupStore.setState({ hasApiKey: true, showModal: false });
      onClose?.();

      // Immediately refetch models so they appear in dropdowns right away
      const { useGlobalDataStore } = await import("../store/globalDataStore");
      await useGlobalDataStore.getState().refetchModels();

      // Notify model inputs to refresh via the typed event bus.
      getEventBus().emit("api-key:saved", { provider: selectedProvider });

      logger.info("[ApiKeySetupModal] Saved API key and refetched models", { provider: selectedProvider });
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (!saved) trackAiKeyFailed(selectedProvider, msg);
      setValidationResult({
        valid: false,
        message: parseErrorMessage(msg, selectedProvider),
      });
    } finally {
      setIsSaving(false);
    }
  }, [apiKey, selectedProvider, onClose, validateProviderAPIKey, keyFileOk]);

  return (
    <Modal
      open={showModal}
      onClose={() => handleDismiss(false)}
      title="Add an API key"
      size="lg"
    >
      <div className="space-y-5">
        <p className="text-sm text-muted-foreground">
          Choose a provider to sign in or add an API key.
        </p>

        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <label className="text-sm font-medium text-foreground">Provider</label>
            {!provider.usesOAuth && (
              <a
                href={provider.docsUrl}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"
              >
                Get a key <ExternalLink className="w-4 h-4" />
              </a>
            )}
          </div>

          <div className="grid grid-cols-2 gap-2">
            {PROVIDERS.map((p) => (
              <button
                key={p.id}
                type="button"
                onClick={() => handleProviderSelect(p.id)}
                className={cn(
                  "flex min-h-[44px] items-center gap-2.5 text-left px-3 py-2 rounded-lg border transition-colors",
                  p.id === selectedProvider
                    ? "border-primary bg-primary/10 ring-2 ring-primary/30 shadow-sm"
                    : "border-border hover:bg-muted"
                )}
              >
                <ProviderLogo provider={p.id} />
                <div className="text-sm font-medium">{p.name}</div>
              </button>
            ))}
          </div>
        </div>

        {/* OAuth Section */}
        {provider.usesOAuth === "copilot" ? (
          <div className="space-y-4">
            <CopilotDevicePanel
              oauth={copilotOAuth}
              onStart={handleConnectCopilot}
            />

            <div className="flex pt-1">
              <button
                type="button"
                onClick={() => handleDismiss(true)}
                className="text-sm text-muted-foreground hover:text-foreground"
              >
                Don't ask again
              </button>
            </div>
          </div>
        ) : provider.usesOAuth ? (
          <div className="space-y-4">
            <OAuthHelperPanel
              providerName={provider.name}
              available={oauthAvailability.available}
              loading={oauthAvailability.loading}
              onRetry={oauthAvailability.recheck}
              problem={oauthAvailability.problem}
              stopped={oauthAvailability.stopped}
              unverified={oauthAvailability.unverified}
              alternative={
                API_KEY_ALTERNATIVE[provider.id]
                  ? {
                      label: "Paste an API key instead",
                      onClick: () => handleProviderSelect(API_KEY_ALTERNATIVE[provider.id]!),
                    }
                  : undefined
              }
              onConnect={handleValidate}
              connecting={isValidating}
              onCancel={handleCancelOAuth}
            />

            {validationResult && (
              <div
                className={cn(
                  "flex items-center gap-2 text-sm p-3 rounded-lg",
                  validationResult.valid
                    ? "bg-emerald-500/10 text-emerald-600 border border-emerald-500/20"
                    : "bg-red-500/10 text-red-600 border border-red-500/20"
                )}
              >
                {validationResult.valid ? (
                  <CheckCircle2 className="w-4 h-4" />
                ) : (
                  <XCircle className="w-4 h-4" />
                )}
                {validationResult.message}
              </div>
            )}

            <div className="flex pt-1">
              <button
                type="button"
                onClick={() => handleDismiss(true)}
                className="text-sm text-muted-foreground hover:text-foreground"
              >
                Don't ask again
              </button>
            </div>
          </div>
        ) : (
          /* Standard API Key Input Section */
          <>
            <div className="space-y-2">
              {serviceAccount ? (
                <ServiceAccountKeyField
                  id="api-key-setup-service-account-key"
                  value={apiKey}
                  onChange={(value) => {
                    setApiKey(value);
                    setKeyFileError(null);
                  }}
                  error={keyFileError}
                  data-testid="api-key-setup-service-account-key"
                />
              ) : (
                <>
                  <label className="text-sm font-medium text-foreground">API key</label>
                  <div className="relative">
                    <input
                      value={apiKey}
                      onChange={(e) => setApiKey(e.target.value)}
                      placeholder={provider.keyFormat}
                      type={showKey ? "text" : "password"}
                      className={cn(
                        "w-full rounded-lg border border-border bg-background px-3 py-2 pr-10 text-sm",
                        "focus:outline-none focus:ring-2 focus:ring-ring"
                      )}
                      autoComplete="off"
                    />
                    <button
                      type="button"
                      onClick={() => setShowKey((v) => !v)}
                      className="absolute right-2 top-1/2 -translate-y-1/2 p-1 text-muted-foreground hover:text-foreground"
                      aria-label={showKey ? "Hide API key" : "Show API key"}
                    >
                      {showKey ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                    </button>
                  </div>
                </>
              )}

              {validationResult && (
                <div
                  className={cn(
                    "text-xs",
                    validationResult.valid ? "text-emerald-500" : "text-red-500"
                  )}
                >
                  {validationResult.message}
                </div>
              )}
            </div>

            <div className="flex items-center justify-between gap-3 pt-1">
              <button
                type="button"
                onClick={() => handleDismiss(true)}
                className="text-sm text-muted-foreground hover:text-foreground"
              >
                Don't ask again
              </button>

              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={handleValidate}
                  disabled={isValidating || isSaving}
                  className={cn(
                    "px-4 py-2 text-sm border border-border rounded-lg hover:bg-muted transition-colors",
                    (isValidating || isSaving) && "opacity-50 cursor-not-allowed"
                  )}
                >
                  {isValidating ? "Validating…" : "Validate"}
                </button>
                <button
                  type="button"
                  onClick={handleSave}
                  disabled={isSaving || isValidating}
                  className={cn(
                    "px-4 py-2 text-sm bg-primary text-primary-foreground rounded-lg hover:bg-primary/90 transition-colors",
                    (isSaving || isValidating) && "opacity-50 cursor-not-allowed"
                  )}
                >
                  {isSaving ? "Saving…" : "Save"}
                </button>
              </div>
            </div>
          </>
        )}
      </div>
    </Modal>
  );
}