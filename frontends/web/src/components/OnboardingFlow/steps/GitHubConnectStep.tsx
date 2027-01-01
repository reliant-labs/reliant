import { useState, useEffect, useRef } from "react";
import { useNavigate } from "@tanstack/react-router";
import { Code, ConnectError } from "@connectrpc/connect";
import { hasErrorReason } from "@/lib/errorReasons";
import { Github, Lock } from "lucide-react";
import { cn } from "@/lib/utils";
import { useProjectStore } from "@/store/projectStore";
import { fetchProjects } from "@/hooks/project-queries";
import type { Project } from "@/store/projectStore";
import { connectGitHub } from "@/lib/github-connect";
import { useEventBus } from "@/lib/event-context";
import { useCompleteOnboarding } from "@/hooks/useOnboardingQueries";
import { trackEvent } from "@/lib/analytics";
import { finalizeOnboardingSideEffects } from "../useOnboardingComplete";
import { leaveOnboarding } from "../leaveOnboarding";
import { markOnboardingFinalized } from "../analytics";
import { describeOnboardingFailure } from "../onboardingErrors";
import { ProvisioningGate } from "../ProvisioningGate";
import { useCommitLaunchPlan } from "../useCommitLaunchPlan";
import type { StepProps } from "../types";
import type { GitRepo } from "@/services/controlPlane/git";
import { RepoSelector } from "@/components/Projects/RepoSelector";
import { cloudPathForRepo, repoNameFromUrl } from "@/lib/cloudProjectPath";
import { addRepoProject } from "../addRepoProject";
import { ensureCommitKey } from "../commitLaunchPlan";
import { ensureMachineForClone } from "../machineForClone";

// Entry to this step is gated by an existing GitHub credential (the
// ProjectChoiceStep "Connect GitHub" button performs the OAuth handshake
// before advancing). If the credential disappears (token revoked, server
// deletes), the picker phase surfaces a Reconnect button — no separate
// "connect" landing page is needed.
type Phase = "picker" | "confirm";

function isMissingGitCredentialError(error: unknown): boolean {
  if (error instanceof ConnectError && error.code === Code.FailedPrecondition) {
    return true;
  }
  return hasErrorReason(error, "git_credential_not_connected");
}

function findProjectByPath(projects: Project[], path: string): Project | undefined {
  return projects.find((project) => project.path === path);
}

export function GitHubConnectStep({ plan, updatePlan, returnTo }: StepProps) {
  const navigate = useNavigate();

  const eventBus = useEventBus();
  const completeOnboardingMutation = useCompleteOnboarding();

  const [phase, setPhase] = useState<Phase>("picker");
  const [connecting, setConnecting] = useState(false);
  const [error, setError] = useState("");
  // The commit point. The clone needs a machine before this runs, so
  // handleConfirm makes one first when there is none (ensureMachineForClone),
  // under the same commit key: this then returns that commit rather than
  // provisioning again.
  const { commit, runCommit, retry } = useCommitLaunchPlan(updatePlan);

  const [selectedRepo, setSelectedRepo] = useState<GitRepo | null>(null);

  // Confirmation state
  const [branch, setBranch] = useState("");

  const [confirmCredentialMissing, setConfirmCredentialMissing] = useState(false);

  const handleConnect = async () => {
    setConnecting(true);
    setError("");
    // Keep the onboarding step/plan params so a web return lands back on this
    // step instead of restarting onboarding; desktop finishes in place.
    const outcome = await connectGitHub();
    if (outcome.kind === "redirecting") return;
    if (outcome.kind === "error") setError(outcome.message);
    setConnecting(false);
  };

  const handleSelectRepo = (repo: GitRepo) => {
    setSelectedRepo(repo);
    setBranch(repo.defaultBranch || "main");
    setPhase("confirm");
  };

  // Starting a machine takes long enough for the person to go Back meanwhile.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const handleConfirm = async () => {
    if (!selectedRepo) return;

    const selectedBranch = branch.trim() || selectedRepo.defaultBranch || "main";
    const projectPath = cloudPathForRepo(selectedRepo);
    const projectName = repoNameFromUrl(selectedRepo.cloneUrl) || selectedRepo.fullName;
    setError("");
    setCloning(true);

    try {
      const committed = { ...plan, commitKey: await ensureCommitKey(plan, updatePlan) };
      const daemonId = await ensureMachineForClone(committed, () => setStartingMachine(true));
      // They left the step: don't clone, or finish onboarding, behind them.
      if (!mounted.current) return;
      setStartingMachine(false);

      // ONE server call adds the project: it starts the clone, creates the
      // project row, and records where the checkout will live. This used to
      // be four calls from here — CloneRepo, CreateProject,
      // MarkProjectInstalled and an already-exists recovery — each able to
      // fail on its own and leave a project with no checkout or a checkout
      // with no project. See addRepoProject.ts.
      const added = await addRepoProject({
        cloneUrl: selectedRepo.cloneUrl,
        branch: selectedBranch,
        path: projectPath,
        name: projectName,
        daemonId,
      });
      const clonedPath = added.clonedPath;

      // Say what actually happened. A queued clone means the checkout does
      // NOT exist yet, and "Opening project" there is the false success this
      // flow exists to avoid.
      eventBus.emit("toast:show", {
        message: added.queued
          ? `Queued — ${projectName} will clone when ${added.machineName || "your machine"} is ready`
          : `Opening project "${projectName}"...`,
        variant: "info",
      });

      // Select the new project so the app opens on it, as the (refetched)
      // project list holds it.
      const listed = await fetchProjects();
      const opened = added.projectId
        ? listed.find((p) => p.id === added.projectId)
        : findProjectByPath(listed, clonedPath);
      if (opened) {
        await useProjectStore.getState().selectProject(opened);
      }

      updatePlan({
        repo: {
          provider: "github",
          url: selectedRepo.cloneUrl,
          branch: selectedBranch,
        },
        localPath: clonedPath,
        projectName,
      });

      await completeOnboardingMutation.mutateAsync({
        compute: plan.compute,
        modelProvider: plan.modelProvider,
      });
      markOnboardingFinalized(plan, "github");
      // This path always shows the gate below, so the exit is always the
      // gate's job.
      await finalizeOnboardingSideEffects();
      await runCommit(committed);
    } catch (err) {
      if (isMissingGitCredentialError(err)) {
        setConfirmCredentialMissing(true);
        setError("");
      } else {
        setConfirmCredentialMissing(false);
        setError(describeOnboardingFailure(err, "We couldn't copy that repository. Try again."));
      }
    } finally {
      setStartingMachine(false);
      setCloning(false);
    }
  };

  // Local pending state: the clone now runs inside addRepoProject rather than
  // a React Query mutation, so there is no mutation.isPending to read.
  const [cloning, setCloning] = useState(false);
  const [startingMachine, setStartingMachine] = useState(false);

  useEffect(() => {
    if (phase === "confirm" && confirmCredentialMissing) {
      trackEvent("github_credential_missing_shown", { phase: "confirm" });
    }
  }, [phase, confirmCredentialMissing]);

  const handleReconnect = () => {
    trackEvent("github_reconnect_clicked", { phase: "confirm" });
    setConfirmCredentialMissing(false);
    void handleConnect();
  };

  // -- Phase: Daemon connecting gate --
  // Rendered after a successful clone + completeOnboarding while we wait for
  // the daemon to come ACTIVE. Takes precedence over the picker / confirm UI.
  if (commit) {
    return (
      <div className="space-y-6">
        <ProvisioningGate
          commit={commit}
          compute={plan.compute}
          onContinue={() =>
            void leaveOnboarding("completed_cloud_gate_continue", navigate, plan.intent, returnTo)
          }
          onRetry={() => void retry(plan)}
        />
      </div>
    );
  }

  // -- Phase: Repo picker --

  if (phase === "picker") {
    return (
      <div className="space-y-6">
        <div className="text-center space-y-2">
          <h2 className="text-xl font-semibold text-foreground">
            Choose a repository
          </h2>
          <p className="text-sm text-muted-foreground">
            Select the repo you want to work on.
          </p>
        </div>

        {/* Back is the wizard footer's (OnboardingPage): a second one here was the same action twice. */}
        <RepoSelector onSelect={handleSelectRepo} analyticsPhase="picker" />
      </div>
    );
  }

  // -- Phase: Confirmation --

  return (
    <div className="space-y-6">
      <div className="text-center space-y-2">
        <h2 className="text-xl font-semibold text-foreground">
          Confirm your selection
        </h2>
        <p className="text-sm text-muted-foreground">
          Reliant will copy this repository onto your machine to work on it.
        </p>
      </div>

      {selectedRepo && (
        <div className="space-y-4">
          {/* Selected repo card */}
          <div className="rounded-lg border border-border/40 p-4 space-y-2">
            <div className="flex items-center gap-2">
              <span className="text-sm font-medium text-foreground">
                {selectedRepo.fullName}
              </span>
              {selectedRepo.private && (
                <span className="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-2xs font-medium bg-muted text-muted-foreground">
                  <Lock className="w-2.5 h-2.5" />
                  Private
                </span>
              )}
            </div>
            {selectedRepo.description && (
              <p className="text-xs text-muted-foreground">{selectedRepo.description}</p>
            )}
            <button
              type="button"
              disabled={cloning}
              onClick={() => {
                setPhase("picker");
                setSelectedRepo(null);
                setBranch("");
              }}
              className="text-xs text-primary-ink hover:text-primary-ink/80 transition-colors"
            >
              Change repo
            </button>
          </div>

          {/* Branch input */}
          <div className="space-y-1.5">
            <label htmlFor="branch-input" className="block text-xs text-muted-foreground">
              Branch
            </label>
            <input
              id="branch-input"
              type="text"
              value={branch}
              onChange={(e) => setBranch(e.target.value)}
              placeholder={selectedRepo.defaultBranch || "main"}
              className={cn(
                "w-full px-3 py-2.5 rounded-lg text-sm transition-colors",
                "bg-background border border-border/40 text-foreground placeholder:text-muted-foreground/50",
                "focus:outline-none focus:ring-2 focus:ring-ring focus:border-primary/50",
              )}
            />
          </div>

          {confirmCredentialMissing ? (
            <div className="rounded-lg border border-destructive/30 bg-destructive/10 p-4 space-y-3">
              <div className="space-y-1">
                <p className="text-sm font-semibold text-foreground">
                  GitHub credential missing
                </p>
                <p className="text-xs text-muted-foreground">
                  Reconnect GitHub, then copy this repository. Your choice of
                  repository and branch is kept.
                </p>
              </div>
              <button
                type="button"
                onClick={() => handleReconnect()}
                disabled={connecting}
                className={cn(
                  "flex items-center justify-center gap-2 w-full py-2.5 rounded-lg text-sm font-semibold transition-colors",
                  connecting
                    ? "bg-muted text-muted-foreground cursor-not-allowed"
                    : "bg-primary text-primary-foreground hover:bg-primary/90",
                )}
              >
                <Github className="w-4 h-4" />
                {connecting ? "Connecting..." : "Reconnect GitHub"}
              </button>
            </div>
          ) : (
            error && <p className="text-xs text-destructive-ink">{error}</p>
          )}

          <button
            type="button"
            onClick={handleConfirm}
            disabled={cloning}
            className={cn(
              "w-full py-3 rounded-lg text-sm font-semibold transition-colors",
              cloning
                ? "bg-muted text-muted-foreground cursor-not-allowed"
                : "bg-primary text-primary-foreground hover:bg-primary/90",
            )}
          >
            {startingMachine ? "Starting your machine..." : cloning ? "Cloning repository..." : "Clone and continue"}
          </button>
        </div>
      )}

      {/* One way back to the picker: "Change repo" on the card above. A
          "Back to repos" link here did the same thing a third time, beside
          the wizard footer's Back (which returns to the previous step). */}
    </div>
  );
}