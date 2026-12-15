import { useEffect, useRef, useState } from "react";
import { AuthorizeOrgPicker, useAuthorizeOrg } from "@/components/Orgs/AuthorizeOrgPicker";
import { getActiveOrgId } from "@/store/activeOrgStore";
import { Check, Loader2, Monitor, Terminal } from "lucide-react";
import { SetupHelp } from "@/components/SetupHelp";

import Button from "@/components/forge-ui/button";
import { cn } from "@/lib/utils";
import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { useDaemonStatus } from "@/hooks/useDaemonStatus";
import { useEventBus } from "@/lib/event-context";
import { getControlPlaneURL } from "@/lib/constants";
import { machineDisplayName } from "@/lib/machineName";
import { CommandBlock } from "@/components/CommandBlock";
import {
  authLogoutCommand,
  daemonStartCommand,
  daemonStartCommandNeedsEditing,
  GATEWAY_URL_PLACEHOLDER,
} from "@/lib/cli-commands";
import {
  decidePendingMachine,
  formatPairingCode,
  lookupPendingMachine,
  normalizePairingCode,
  PairingError,
  type PendingMachine,
} from "@/services/controlPlane/pairing";
import {
  describeTerminal,
  ReliantDownloadOptions,
  supportsHomebrewCask,
  useDetectedOS,
} from "@/components/ReliantDownloadOptions";

/**
 * Why the caller shows the panel, which decides what counts as "connected":
 *
 * - "bootstrap" — the caller is blocked until SOME machine exists
 *   (onboarding's compute step). Any connected machine finishes the job.
 * - "add" — the caller is adding ANOTHER machine and waits for it (the Add
 *   machine sheet). Only a machine that was not in the list when the panel
 *   opened counts: the one already connected is not the one being set up.
 * - "reference" — standing instructions (Settings → Machines). Pairing still
 *   works from here, but nothing waits and nothing is reported up.
 */
export type PairMachineMode = "bootstrap" | "add" | "reference";

interface PairMachinePanelProps {
  /** Fired once, with the machine's id, when the awaited machine connects. */
  onConnected?: (daemonId: string) => void;
  /**
   * Fired when the person approves a machine here. From then on the wait is
   * on the machine, not on the person, so a caller timing the wait restarts
   * its clock and names the machine (onboarding's ConnectWait).
   */
  onApproved?: (machine: PendingMachine) => void;
  /** See PairMachineMode. Defaults to "add". */
  mode?: PairMachineMode;
  /** A code to start from: the CLI's printed link carries one. */
  initialCode?: string;
}

/**
 * How often the machine list is re-read between approving a machine and
 * seeing it connect, and for how long.
 *
 * The list is otherwise kept fresh by push on the app shell's update stream
 * plus a 60s safety poll (useDaemonStatus). Onboarding runs outside the shell,
 * so it has no stream: an approved machine that connected within seconds sat
 * unseen until the next 60s poll, behind a "taking longer than usual" warning
 * (2026-12-04 onboarding report). The CLI polls for its credential every 5s
 * (RFC 8628 interval) and connects at once, so a short poll bounded to this
 * one wait finds it within seconds and costs nothing once it has.
 */
export const APPROVED_MACHINE_POLL_MS = 3_000;
export const APPROVED_MACHINE_POLL_FOR_MS = 5 * 60_000;

/**
 * The words for a pairing call that failed. A PairingError already speaks to
 * the person; anything else (a dropped connection, a transport error) gets a
 * plain sentence rather than its raw text, which can be as bare as
 * "[unimplemented] HTTP 404".
 */
function pairingFailure(err: unknown, action: string): string {
  if (err instanceof PairingError) return err.message;
  return `Could not ${action}. Check your connection and try again.`;
}

function StepHeading({ index, title, tone = "neutral" }: { index: number; title: string; tone?: "accent" | "neutral" }) {
  return (
    <div className="flex items-center gap-2">
      <span
        className={cn(
          "flex h-5 w-5 flex-shrink-0 items-center justify-center rounded-full text-2xs font-semibold",
          tone === "accent" ? "bg-primary/15 text-primary-ink" : "bg-muted text-muted-foreground",
        )}
      >
        {index}
      </span>
      <span className="text-sm font-medium text-foreground">{title}</span>
    </div>
  );
}

/** A command to paste, selectable in one click (the same treatment as the start command). */
function CommandLine({ command }: { command: string }) {
  return <CommandBlock command={command} label="command" />;
}

type Approval =
  | { kind: "enter" }
  | { kind: "looking" }
  | { kind: "confirm"; machine: PendingMachine }
  | { kind: "deciding"; machine: PendingMachine; approved: boolean }
  | { kind: "approved"; machine: PendingMachine }
  | { kind: "declined" };

/**
 * Connect your own computer — a laptop or a server — by PAIRING it.
 *
 * `reliant daemon start` on that machine prints a short code. Typed in here,
 * the code turns this panel into the approval: "Approve machine
 * <hostname>?". The CLI was waiting for exactly that answer, so it connects,
 * and the panel sees a new machine arrive in the registry.
 *
 * This replaced generate-a-token, copy it, paste it into a command, paste it
 * again at the command's prompt. Nothing secret crosses the clipboard now:
 * the code is useless without a signed-in person approving it here, and the
 * credential goes straight from the control plane to the CLI.
 *
 * The CLI also prints a link that approves the same code; whichever the
 * person uses, the machine connecting is what this panel waits for.
 */
export function PairMachinePanel({ onConnected, onApproved, mode = "add", initialCode = "" }: PairMachinePanelProps) {
  const { activeDaemon, daemons, loading: daemonLoading, refresh: refreshDaemons } = useDaemonStatus();
  const detectedOS = useDetectedOS();
  const events = useEventBus();
  const notifiedRef = useRef(false);
  const [code, setCode] = useState(formatPairingCode(initialCode));
  const [approval, setApproval] = useState<Approval>({ kind: "enter" });
  const [error, setError] = useState<string | null>(null);
  // The org the machine being approved will act in. The active org is the starting point.
  const authorizeOrg = useAuthorizeOrg(getActiveOrgId());

  // The machines that existed when the panel opened. In "add" mode none of
  // them is the one the user is setting up.
  const knownIdsRef = useRef<Set<string> | null>(null);
  if (knownIdsRef.current === null && !daemonLoading) {
    knownIdsRef.current = new Set(daemons.map((d) => d.daemonId));
  }
  const known = knownIdsRef.current;
  const connected =
    mode === "add"
      ? known
        ? daemons.find((d) => d.status === DaemonStatus.ACTIVE && !known.has(d.daemonId))
        : undefined
      : mode === "bootstrap"
        ? activeDaemon
        : undefined;

  useEffect(() => {
    if (!connected || notifiedRef.current) return;
    notifiedRef.current = true;
    onConnected?.(connected.daemonId);
  }, [connected, onConnected]);

  // Approved, not yet connected: look for the machine every few seconds
  // (APPROVED_MACHINE_POLL_MS says why), and stop once it is here.
  const awaitingApproved = approval.kind === "approved" && !connected;
  useEffect(() => {
    if (!awaitingApproved || !refreshDaemons) return;
    refreshDaemons();
    const startedAt = Date.now();
    const id = setInterval(() => {
      if (Date.now() - startedAt >= APPROVED_MACHINE_POLL_FOR_MS) {
        clearInterval(id);
        return;
      }
      refreshDaemons();
    }, APPROVED_MACHINE_POLL_MS);
    return () => clearInterval(id);
  }, [awaitingApproved, refreshDaemons]);

  // ── Electron: is the `reliant` CLI on PATH on this machine? ──────────────
  const isElectron = typeof window !== "undefined" && !!window.electronAPI;
  const [cliInstalled, setCliInstalled] = useState<boolean | null>(null);
  const [cliPath, setCliPath] = useState<string | null>(null);
  const [installingCli, setInstallingCli] = useState(false);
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
        if (!cancelled) setCliInstalled(false);
      });
    return () => {
      cancelled = true;
    };
  }, [isElectron]);

  const handleInstallCli = async () => {
    if (!window.electronAPI?.installCLI) return;
    setInstallingCli(true);
    setError(null);
    try {
      const result = await window.electronAPI.installCLI();
      if (result.success) {
        const status = await window.electronAPI.getCliStatus?.();
        setCliInstalled(status ? status.installed : true);
        setCliPath(status?.path ?? null);
        events.emit("toast:show", { message: result.message || "CLI installed", variant: "success" });
      } else {
        setError(result.error || "Failed to install the CLI");
      }
    } catch {
      setError("Could not install the CLI. Try again.");
    } finally {
      setInstallingCli(false);
    }
  };

  const lookUp = async () => {
    setError(null);
    setApproval({ kind: "looking" });
    try {
      const machine = await lookupPendingMachine(code);
      if (machine.kind === "cli_login") {
        // This sheet waits for a machine to connect. A CLI sign-in's code is
        // approved on the page its terminal linked, which says what it is.
        setApproval({ kind: "enter" });
        setError("That code signs in the Reliant CLI, not a sandbox. Open the link your terminal printed to approve it.");
        return;
      }
      setApproval({ kind: "confirm", machine });
    } catch (err) {
      setApproval({ kind: "enter" });
      setError(
        err instanceof PairingError && err.notFound
          ? "No computer is waiting with that code. Check it against your terminal — a code lasts ten minutes."
          : pairingFailure(err, "look up the code"),
      );
    }
  };

  const decide = async (machine: PendingMachine, approved: boolean) => {
    setError(null);
    setApproval({ kind: "deciding", machine, approved });
    try {
      await decidePendingMachine(machine.userCode, approved, approved ? authorizeOrg.orgId : null);
      setApproval(approved ? { kind: "approved", machine } : { kind: "declined" });
      if (approved) onApproved?.(machine);
    } catch (err) {
      setApproval({ kind: "confirm", machine });
      setError(pairingFailure(err, "record your answer"));
    }
  };

  // Is Reliant already installed SOMEWHERE? Then installing is not a step:
  // the panel leads with the command, and the downloads fold (never vanish)
  // into "Install Reliant on another computer" under the steps.
  const installLikelyDone = cliInstalled === true || isElectron || daemons.length > 0;
  const runStep = installLikelyDone ? 1 : 2;
  const codeStep = runStep + 1;
  const installEvidenceNote =
    cliInstalled === true
      ? "The reliant CLI is already installed on this computer."
      : isElectron
        ? "You are running the Reliant desktop app, so it is already installed here."
        : daemons.length > 0
          ? "You already have a sandbox connected. To set up another computer, install Reliant on it first."
          : undefined;
  const terminal = describeTerminal(detectedOS);

  if (connected) {
    return (
      <div className="flex items-start gap-3 rounded-lg border border-success/30 bg-success/5 px-4 py-3" role="status">
        <Check className="mt-0.5 h-4 w-4 text-success" />
        <div>
          <h3 className="text-sm font-medium text-foreground">{machineDisplayName(connected)} is connected</h3>
          <p className="mt-0.5 text-xs text-muted-foreground">Your projects can run on it now.</p>
        </div>
      </div>
    );
  }

  const normalized = normalizePairingCode(code);

  return (
    <div className="space-y-4">
      {/* Every step is the same inset well (bg-background + border-border/60,
          the web-styling elevation rule); step 1's number carries the accent
          as "start here" rather than a tinted box competing with the selection
          above it. */}
      {!installLikelyDone && (
        <section className="space-y-3 rounded-lg border border-border/60 bg-background p-4">
          <StepHeading index={1} title="Download / install" tone="accent" />
          <ReliantDownloadOptions hideHelp />
        </section>
      )}

      <section className="space-y-4 rounded-lg border border-border/60 bg-background p-4">
        <div className="space-y-2">
          <StepHeading index={runStep} title="Run the command" tone={runStep === 1 ? "accent" : "neutral"} />
          <p className="text-xs text-muted-foreground">On the computer you want to connect. It prints a pairing code.</p>
          {isElectron && cliInstalled === false && (
            <div className="space-y-2 rounded border border-warning/30 bg-warning/5 p-2.5">
              <p className="flex items-start gap-2 text-xs text-warning-ink">
                <Terminal className="mt-0.5 h-3.5 w-3.5 flex-shrink-0" />
                <span>
                  The <code className="font-mono">reliant</code> command is not on your PATH yet.
                  {supportsHomebrewCask(detectedOS) ? " Install it here, or with the Homebrew cask." : " Install it here."}
                </span>
              </p>
              <Button size="xl" variant="outline" onClick={() => void handleInstallCli()} loading={installingCli}>
                {installingCli ? "Installing…" : "Install reliant CLI"}
              </Button>
            </div>
          )}
          <CommandLine command={daemonStartCommand()} />
          {daemonStartCommandNeedsEditing() && (
            <p className="text-xs text-warning-ink">
              Replace {GATEWAY_URL_PLACEHOLDER} with your daemon-gateway address first — on localhost the machine cannot
              infer it.
            </p>
          )}
        </div>

        <div className="space-y-2 border-t border-border/50 pt-4">
          <StepHeading index={codeStep} title={getControlPlaneURL() ? "Enter pairing code" : "Connect with a token"} />
          {!getControlPlaneURL() ? (
            // A deployment with no Reliant control plane has nothing to pair
            // through: the machine connects with an access token instead.
            <div className="space-y-2" data-testid="pair-token-fallback">
              <p className="text-xs leading-relaxed text-muted-foreground">
                This deployment has no Reliant control plane to pair through. Create an access token under Settings →
                Access tokens, then run this and paste it:
              </p>
              <CommandLine command="reliant daemon start --token" />
            </div>
          ) : approval.kind === "confirm" || approval.kind === "deciding" ? (
            <div className="space-y-3 rounded-lg border border-border bg-card p-3" data-testid="pair-confirm">
              <div className="flex items-start gap-3">
                <Monitor className="mt-0.5 h-4 w-4 text-muted-foreground" aria-hidden="true" />
                <div className="min-w-0">
                  <p className="text-sm font-medium text-foreground">
                    Approve machine {approval.machine.hostname || "with this code"}?
                  </p>
                  <p className="mt-0.5 text-xs text-muted-foreground">
                    {[approval.machine.platform, `code ${approval.machine.userCode}`].filter(Boolean).join(" · ")}. It
                    will run your projects as you — only approve a computer you just started.
                  </p>
                </div>
              </div>
              <AuthorizeOrgPicker
                orgs={authorizeOrg.orgs}
                error={authorizeOrg.failed}
                onRetry={authorizeOrg.retry}
                orgId={authorizeOrg.orgId}
                onChoose={authorizeOrg.choose}
                disabled={approval.kind === "deciding"}
                noun="this computer"
              />
              <div className="flex gap-2">
                <Button
                  size="xl"
                  onClick={() => void decide(approval.machine, true)}
                  loading={approval.kind === "deciding" && approval.approved}
                  disabled={approval.kind === "deciding" || !authorizeOrg.ready}
                >
                  Approve
                </Button>
                <Button
                  size="xl"
                  variant="ghost"
                  onClick={() => void decide(approval.machine, false)}
                  disabled={approval.kind === "deciding"}
                >
                  Not my computer
                </Button>
              </div>
            </div>
          ) : approval.kind === "approved" ? (
            <div className="flex items-center gap-2 text-xs text-muted-foreground" role="status">
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
              <span>
                Approved. Waiting for {approval.machine.hostname || "the computer"} to connect…
              </span>
            </div>
          ) : (
            <form
              className="flex gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (normalized.length === 8) void lookUp();
              }}
            >
              <input
                aria-label="Pairing code"
                value={code}
                onChange={(e) => setCode(formatPairingCode(e.target.value))}
                placeholder="BDFG-HJKL"
                autoComplete="off"
                spellCheck={false}
                maxLength={9}
                className="min-h-[44px] min-w-0 w-36 rounded-md border border-border bg-background px-3 py-1.5 font-mono text-sm text-foreground"
              />
              <Button type="submit" size="xl" className="min-h-[44px]" disabled={normalized.length !== 8} loading={approval.kind === "looking"}>
                Continue
              </Button>
            </form>
          )}
          {approval.kind === "declined" && (
            <p className="text-xs text-muted-foreground">Declined. That computer was not connected.</p>
          )}

        </div>
      </section>

      {error && <p className="text-center text-xs text-destructive-ink">{error}</p>}

      {installLikelyDone && (
        <SetupHelp label="Install Reliant on another computer">
          <ReliantDownloadOptions hideHelp />
        </SetupHelp>
      )}

      <SetupHelp>
        <p>The installer includes the CLI and adds it to your PATH when you first open the app. The desktop app connects automatically on this computer.</p>
        {installEvidenceNote && <p>{installEvidenceNote}</p>}
        {cliPath && <p>CLI location: <code>{cliPath}</code></p>}
        <p>{terminal.howToOpen} Paste the command and press Enter.</p>
        {mode !== "reference" && <p>This moves on by itself once the computer connects.</p>}
        {getControlPlaneURL() && (approval.kind === "enter" || approval.kind === "looking") && (
          <div className="space-y-2" data-testid="pair-no-code-hint">
            <p><strong>Not seeing a code?</strong> That computer may be signed in to another account. Sign it out there, then start it again:</p>
            <CommandLine command={authLogoutCommand()} />
            <CommandLine command={daemonStartCommand()} />
          </div>
        )}
      </SetupHelp>
    </div>
  );
}
