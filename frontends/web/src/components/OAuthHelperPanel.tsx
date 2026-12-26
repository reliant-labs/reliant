import { useEffect, useState } from "react";
import { Loader2, Terminal } from "lucide-react";
import { cn } from "@/lib/utils";
import type { OAuthHelperProblemReason } from "@/lib/oauth-local";
import { authServeCommand } from "@/lib/cli-commands";
import { CommandBlock } from "@/components/CommandBlock";
import { SetupHelp } from "@/components/SetupHelp";
import { chatSetupPath } from "@/components/OnboardingFlow/onboardingGatePolicy";
import {
  describeTerminal,
  ReliantDownloadOptions,
  useDetectedOS,
} from "@/components/ReliantDownloadOptions";

export interface OAuthHelperPanelProps {
  /** Display name of the OAuth provider (e.g. "Claude Code", "Codex"). */
  providerName: string;
  /** Whether the localhost OAuth helper is reachable. */
  available: boolean;
  /** True while an availability check is in flight. */
  loading: boolean;
  /** Re-check helper availability on demand. */
  onRetry: () => void;
  /** Why the helper is unavailable, when the availability check knows. */
  problem?: OAuthHelperProblemReason | null;
  /** The availability check gave up polling; only Retry asks again. */
  stopped?: boolean;
  /**
   * This browser cannot check for the helper (Safari), so `available` is true
   * without proof: Login is offered, and the instructions stay on screen.
   */
  unverified?: boolean;
  /**
   * A way out that works without the helper (an API key, Reliant credit).
   * Offered beside the instructions so a user without a computer to run them
   * on is never left with only a Retry button.
   */
  alternative?: { label: string; onClick: () => void };
  /** A smaller second way out (Reliant credit), shown after `alternative`. */
  secondaryAlternative?: { label: string; onClick: () => void };
  /**
   * Choose this provider now and finish the sign-in later, once the helper is
   * running. Shown while the helper is unavailable so nobody is stuck on a
   * panel that cannot succeed yet.
   */
  later?: { label: string; onClick: () => void; busy?: boolean };
  /** Start the OAuth flow for this provider. */
  onConnect: () => void;
  /** True while the OAuth flow is in progress. */
  connecting: boolean;
  /**
   * Abandon an in-flight sign-in.
   *
   * Without this the panel is a dead end while `connecting`: the login button
   * is disabled, and only the provider redirect can re-enable it. A user who
   * closed the tab or dismissed the consent screen produces no redirect, so the
   * spinner stays until the receiver's own timeout — ten minutes on desktop,
   * never in web mode — and quitting the app is the only way out.
   *
   * Cancelling also releases the loopback port immediately, which matters for
   * Codex: its port 1455 is fixed by OpenAI, so a leaked listener blocks every
   * later attempt.
   *
   * Optional only so callers that genuinely cannot abort keep compiling; they
   * get the old disabled button rather than one that lies about what it does.
   */
  onCancel?: () => void;
  /** Override the login button label. Defaults to `Login with ${providerName}`. */
  connectLabel?: string;
  /** Layout for the action button row. */
  buttonAlign?: "stretch" | "end";
  /** Visual treatment for the login button. */
  buttonVariant?: "primary" | "subtle";
  /** Text density. `compact` is suitable for tight onboarding layouts. */
  size?: "default" | "compact";
  /**
   * Draw the panel's own inset frame and "Authenticate via X" title. False
   * when a host already frames and titles it (Settings' connect panel), so the
   * flow does not sit in a well inside a well.
   */
  framed?: boolean;
}

function helperProblemCopy(
  problem: OAuthHelperProblemReason | null,
  providerName: string,
): string {
  switch (problem) {
    // Says plainly that the helper is NOT the missing machine. Above the "run
    // `reliant auth serve`" step, the old "no machine… needs the desktop app
    // or CLI" read as "run this and you are connected", and a user who did
    // waited for a machine that never appeared.
    case "no_machine":
      return `No machine is connected to your account. You don't need one to sign in to ${providerName}: the helper below handles only the sign-in, and does not connect a machine.`;
    case "machine_offline":
      return "Your machine is not answering right now. Check that the Reliant desktop app or CLI is still running on your computer.";
    case "not_colocated":
      return `Your connected machine is not this computer, so ${providerName} sign-in cannot reach it. Run the helper below on this computer.`;
    default:
      return "The sign-in helper is not running on this computer.";
  }
}

/**
 * Renders the "Authenticate via X" panel shared across the API key setup modal,
 * settings, and onboarding. Handles the "OAuth helper not running" state with a
 * code block + retry button, and the available state with a login button.
 *
 * When the helper isn't running we also surface how to install the `reliant`
 * CLI (the command runs through it), reusing the same install command as the
 * self-hosted-daemon flow. Inside the desktop app we can detect whether the
 * CLI is already on PATH and offer a one-click install when it isn't.
 */
export function OAuthHelperPanel({
  providerName,
  available,
  loading,
  onRetry,
  problem = null,
  stopped = false,
  unverified = false,
  alternative,
  secondaryAlternative,
  later,
  onConnect,
  connecting,
  onCancel,
  connectLabel,
  buttonAlign = "end",
  buttonVariant = "primary",
  size = "default",
  framed = true,
}: OAuthHelperPanelProps) {
  const compact = size === "compact";
  const bodyText = compact ? "text-xs leading-relaxed" : "text-sm";
  const codeText = compact ? "text-sm" : "text-sm";

  // ──────────────────────────────────────────────────────────────────────────
  // CLI install state (Electron only). The desktop app auto-installs `reliant`
  // to PATH at first launch (see electron/src/cli-installer.js). We poll the
  // status so we can hide the manual install command when the CLI is already
  // available, and offer a one-click install when it is not. Outside Electron
  // (plain browser) we always show the manual install command.
  // Mirrors the pattern in SelfHostedDaemonConnect.tsx.
  // ──────────────────────────────────────────────────────────────────────────
  const isElectron = typeof window !== "undefined" && !!window.electronAPI;
  const { howToOpen: terminalHowToOpen } = describeTerminal(useDetectedOS());
  const [cliInstalled, setCliInstalled] = useState<boolean | null>(null);
  const [cliPath, setCliPath] = useState<string | null>(null);
  const [installingCli, setInstallingCli] = useState(false);
  const [installError, setInstallError] = useState<string | null>(null);

  useEffect(() => {
    if (!isElectron || !window.electronAPI?.getCliStatus) return;
    let cancelled = false;
    window.electronAPI
      .getCliStatus()
      .then((status) => {
        if (cancelled) return;
        setCliInstalled(status.installed);
        setCliPath(status.path);
      })
      .catch(() => {
        if (cancelled) return;
        setCliInstalled(false);
      });
    return () => {
      cancelled = true;
    };
  }, [isElectron]);

  const handleInstallCli = async () => {
    if (!window.electronAPI?.installCLI) return;
    setInstallingCli(true);
    setInstallError(null);
    try {
      const result = await window.electronAPI.installCLI();
      if (result.success) {
        if (window.electronAPI.getCliStatus) {
          const status = await window.electronAPI.getCliStatus();
          setCliInstalled(status.installed);
          setCliPath(status.path);
        } else {
          setCliInstalled(true);
        }
      } else {
        setInstallError(result.error || "Failed to install CLI");
      }
    } catch (err) {
      setInstallError(
        err instanceof Error ? err.message : "Failed to install CLI",
      );
    } finally {
      setInstallingCli(false);
    }
  };

  const loginButtonClass =
    buttonVariant === "subtle"
      ? "border border-primary/40 bg-primary/10 text-primary-ink hover:bg-primary/20"
      : "bg-primary text-primary-foreground hover:bg-primary/90";

  const loginButton = (
    <button
      type="button"
      onClick={onConnect}
      disabled={connecting || loading || !available}
      className={cn(
        "inline-flex min-h-[44px] items-center justify-center gap-2 rounded-lg px-4 py-2.5 text-sm font-semibold transition-colors disabled:cursor-not-allowed disabled:opacity-50",
        buttonAlign === "stretch" && "w-full",
        loginButtonClass,
      )}
    >
      {connecting && <Loader2 className="h-4 w-4 animate-spin" />}
      {connectLabel ?? `Login with ${providerName}`}
    </button>
  );

  // Shown only while a flow is in flight, and deliberately beside the spinner
  // rather than replacing it: the flow may still complete, so this offers a way
  // out without implying the attempt has already failed.
  const cancelButton = connecting && onCancel && (
    <button
      type="button"
      onClick={onCancel}
      className={cn(
        "min-h-[44px] rounded-lg border border-border bg-background px-4 py-2.5 text-sm font-medium transition-colors hover:bg-foreground/5",
        buttonAlign === "stretch" && "w-full",
      )}
    >
      Cancel
    </button>
  );

  const retryButton = (
    <button
      type="button"
      onClick={onRetry}
      disabled={loading}
      className={cn(
        "min-h-[44px] rounded-lg border border-border bg-background px-4 py-2 text-sm transition-colors hover:bg-foreground/5 disabled:opacity-50",
        buttonAlign === "stretch" && "w-full",
      )}
    >
      {loading ? "Checking…" : "Retry"}
    </button>
  );

  // Whether to show the manual install command. In Electron we hide it once the
  // CLI is confirmed installed (we show a confirmation line instead); everywhere
  // else we always show it.
  const showManualInstall = !isElectron || cliInstalled !== true;

  return (
    <div
      className={cn(
        "space-y-3",
        // An inset (bg-background + border), never bg-muted: muted lifts in
        // dark mode and recesses in light, so it read as a slab on one of them.
        framed && "rounded-lg border border-border/60 bg-background p-4",
      )}
    >
      <div className="space-y-2">
        {framed && (
          <p className="text-sm font-medium text-foreground">
            Authenticate via {providerName}
          </p>
        )}
        <p className={cn(bodyText, "text-muted-foreground")}>
          {connecting
            ? // Names what the app is waiting on. A bare spinner is
              // indistinguishable from a hung app, which is what made users
              // quit and reopen rather than finish or cancel.
              `Finish signing in to ${providerName} in your browser, or cancel to start over.`
            : available
              ? `Sign in with ${providerName} to connect your account.`
              : "Start the sign-in helper on your computer."}
        </p>
        {!available && !loading && !connecting && (problem || stopped) && (
          <div
            role="status"
            data-testid="oauth-helper-problem"
            className={cn(
              "space-y-2 rounded-lg border border-warning/30 bg-warning/5 p-3 text-warning-ink",
              bodyText,
            )}
          >
            <p>{helperProblemCopy(problem, providerName)}</p>
            {problem === "no_machine" && (
              <p>
                {/* A new tab, so this panel (and its watch for the helper)
                    survives; returning to it re-checks at once. */}
                <a
                  href={chatSetupPath("connect-machine")}
                  target="_blank"
                  rel="noopener noreferrer"
                  data-testid="oauth-helper-connect-machine"
                  className="font-medium underline underline-offset-2 hover:no-underline"
                >
                  Connect a machine
                </a>{" "}
                to run chats on your computer or in the cloud.
              </p>
            )}
            {stopped && (
              <p>This page keeps watching for the helper and continues once it is running.</p>
            )}
            {/* The probe is a fetch from this page to 127.0.0.1, which some
                browsers block or put behind a prompt; a helper that is running
                then looks exactly like one that is not. */}
            {problem !== "machine_offline" && (
              <p data-testid="oauth-helper-browser-hint">
                Already running it? Your browser may be blocking localhost: allow Chrome&apos;s local network prompt, or lower Brave Shields for this site.
              </p>
            )}
            {later && (
              <button
                type="button"
                onClick={later.onClick}
                disabled={later.busy}
                className="block w-full rounded-lg bg-primary px-3 py-2 text-sm font-semibold text-primary-foreground transition-colors hover:bg-primary/90 disabled:opacity-50"
              >
                {later.label}
              </button>
            )}
            {(alternative || secondaryAlternative) && (
              <p className="flex flex-wrap items-center gap-x-3 gap-y-1">
                {alternative && (
                  <button
                    type="button"
                    onClick={alternative.onClick}
                    className="font-medium underline underline-offset-2 hover:no-underline"
                  >
                    {alternative.label}
                  </button>
                )}
                {secondaryAlternative && (
                  <button
                    type="button"
                    onClick={secondaryAlternative.onClick}
                    className="text-xs underline underline-offset-2 opacity-80 hover:no-underline hover:opacity-100"
                  >
                    {secondaryAlternative.label}
                  </button>
                )}
              </p>
            )}
          </div>
        )}
        {unverified && !loading && !connecting && (
          <p
            data-testid="oauth-helper-unverified"
            className={cn(bodyText, "text-muted-foreground")}
          >
            This browser can&apos;t check whether the sign-in helper is running. If the Reliant
            desktop app or daemon isn&apos;t running on this computer, start the helper with the
            command below, then log in: sign-in continues in a new tab. If that tab can&apos;t
            connect to 127.0.0.1, the helper isn&apos;t running.
          </p>
        )}
        {(!available || (unverified && !connecting)) && !loading && (
          <div className="space-y-3">
            {/* ── STEP 1: install ────────────────────────────────────────
            
                Same defect as the self-hosted connect panel, same fix: the
                download block and the "then run this" command were adjacent
                blocks in one flat `space-y-3` stack, distinguished only by
                two lines of muted prose. The install half now sits in its own
                tinted container so the boundary is a surface change, and both
                halves are numbered — "Install it:" followed by "Then run:"
                described a sequence without ever presenting one. */}
            <div className="space-y-2 rounded-lg border border-border/60 bg-background p-3">
              <p className={cn(bodyText, "font-medium text-foreground")}>
                1. Download / install
              </p>

              {isElectron && cliInstalled === false && (
                <button
                  type="button"
                  onClick={handleInstallCli}
                  disabled={installingCli}
                  className={cn(
                    "inline-flex w-full items-center justify-center gap-2 rounded-md px-3 py-2 text-sm font-medium transition-colors",
                    installingCli
                      ? "cursor-not-allowed opacity-50 bg-foreground text-background"
                      : "bg-foreground text-background hover:bg-foreground/90",
                  )}
                >
                  {installingCli ? (
                    <Loader2 className="h-4 w-4 animate-spin" />
                  ) : (
                    <Terminal className="h-4 w-4" />
                  )}
                  {installingCli ? "Installing…" : "Install reliant CLI"}
                </button>
              )}

              {isElectron && cliInstalled === true && <p className="text-xs text-success-ink">CLI installed</p>}

              {/* The full download story — platform-detected build, every
                  other platform, and Homebrew. Previously this rendered the
                  Homebrew one-liner alone, which is wrong on Windows and Linux
                  and left those users with no way forward on the only screen
                  that could unblock them. */}
              {showManualInstall && (
                <ReliantDownloadOptions
                  purpose="ai_sign_in"
                  size={compact ? "compact" : "default"}
                  // Inside the desktop app Reliant is by definition already
                  // downloaded, so leading with the download block buries the
                  // command that actually unblocks the user. Folded, not
                  // removed: the helper may be needed on another machine.
                  defaultCollapsed={isElectron}
                  hideHelp
                />
              )}

              {installError && (
                <p className="text-xs text-destructive-ink">{installError}</p>
              )}
            </div>

            {/* ── STEP 2: run the helper ─────────────────────────────────── */}
            <div className="space-y-1.5 rounded-lg border border-border/60 bg-background p-3">
              <p className={cn(bodyText, "font-medium text-foreground")}>
                2. Run the command
              </p>
              <CommandBlock
                command={authServeCommand()}
                label="sign-in helper command"
                codeClassName={codeText}
              />
              <p className={cn(bodyText, "text-muted-foreground")}>
                It handles the {providerName} sign-in only. It does not connect a machine.
              </p>
            </div>
            <SetupHelp>
              <p>The installer includes the CLI and adds it to your PATH when you first open the app. If you already use the desktop app, skip the download.</p>
              {cliPath && <p>CLI location: <code>{cliPath}</code></p>}
              <p>{terminalHowToOpen} Paste the command and press Enter, then retry here.</p>
              <p>Keep the terminal open while signing in. If sign-in stalls or you close the browser tab, cancel and try again.</p>
            </SetupHelp>
          </div>
        )}
      </div>
      <div
        className={cn(
          "flex gap-2 pt-1",
          buttonAlign === "stretch" ? "justify-stretch" : "justify-end",
        )}
      >
        {available ? loginButton : retryButton}
        {cancelButton}
      </div>
    </div>
  );
}
