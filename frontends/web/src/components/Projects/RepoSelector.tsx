/**
 * RepoSelector — reusable GitHub repo picker.
 *
 * Renders the authenticated user's GitHub repo list (via
 * `useGitRepos()` -> `gitService.listRepos`) with a search box and inline
 * "credential missing" reconnect UI. Calls `onSelect` with the chosen repo.
 *
 * Extracted from `OnboardingFlow/steps/GitHubConnectStep.tsx` so the
 * Add project dialog's "Clone a repository" step can render the same picker
 * inside a modal without duplicating the repo-list / search / reconnect
 * plumbing.
 */
import { useEffect, useMemo, useState } from "react";
import type { FormEvent } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { userMessage } from "@reliantlabs/forge-web-runtime";
import { hasErrorReason } from "@/lib/errorReasons";
import { Github, Lock } from "lucide-react";
import { cn } from "@/lib/utils";
import { connectGitHub } from "@/lib/github-connect";
import { useGitRepos } from "@/hooks/useOnboardingQueries";
import { useGitHubCredential } from "@/hooks/useGitHubCredential";
import { trackEvent } from "@/lib/analytics";
import type { GitRepo } from "@/services/controlPlane/git";
import { ManageGitHubAccess } from "./ManageGitHubAccess";

export function isMissingGitCredentialError(error: unknown): boolean {
  if (error instanceof ConnectError && error.code === Code.FailedPrecondition) {
    return true;
  }
  return hasErrorReason(error, "git_credential_not_connected");
}

function formatUpdated(updatedAt: string): string {
  if (!updatedAt) return "";
  const d = new Date(updatedAt);
  if (isNaN(d.getTime())) return "";
  const diffMs = Date.now() - d.getTime();
  const diffDays = Math.floor(diffMs / (1000 * 60 * 60 * 24));
  if (diffDays === 0) return "today";
  if (diffDays === 1) return "yesterday";
  if (diffDays < 30) return `${diffDays}d ago`;
  if (diffDays < 365) return `${Math.floor(diffDays / 30)}mo ago`;
  return `${Math.floor(diffDays / 365)}y ago`;
}

function parseGitHubRepoUrl(value: string): Pick<GitRepo, "fullName" | "cloneUrl"> | null {
  const trimmed = value.trim();
  const match = trimmed.match(
    /^(?:https?:\/\/github\.com\/|git@github\.com:)([^/\s]+)\/([^/\s]+?)(?:\.git)?\/?$/i,
  );
  if (!match) return null;

  const owner = match[1];
  const repo = match[2];
  return {
    fullName: `${owner}/${repo}`,
    cloneUrl: `https://github.com/${owner}/${repo}.git`,
  };
}

interface RepoSelectorProps {
  /** Invoked when the user confirms a repo selection. */
  onSelect: (repo: GitRepo) => void;
  /** Optional return-path passed to the OAuth handler when the user
   *  clicks "Reconnect GitHub". Defaults to the current location. */
  oauthReturnTo?: string;
  /** Optional analytics tag to differentiate where the picker was opened. */
  analyticsPhase?: string;
  /** A repository URL to start the URL field with; the reader still confirms it. */
  initialUrl?: string;
}

export function RepoSelector({ onSelect, oauthReturnTo, analyticsPhase, initialUrl }: RepoSelectorProps) {
  const {
    data: reposData,
    isLoading: reposLoading,
    isError: reposIsError,
    error: reposQueryError,
    refetch: fetchRepos,
  } = useGitRepos();
  const repos = reposData?.repos ?? [];
  // The sentence, not ConnectError's "[code] …" framing.
  const reposError = reposQueryError instanceof Error ? userMessage(reposQueryError, "Couldn't list your repositories.") : "";
  const reposCredentialMissing = isMissingGitCredentialError(reposQueryError);

  const {
    installUrl,
    installations,
    kind,
    refresh: refreshCredential,
  } = useGitHubCredential();

  const [search, setSearch] = useState("");
  const [manualUrl, setManualUrl] = useState(initialUrl ?? "");
  const [manualBranch, setManualBranch] = useState("main");
  const [manualError, setManualError] = useState("");
  const [connecting, setConnecting] = useState(false);
  const [error, setError] = useState("");

  // Auto-load on mount.
  useEffect(() => {
    if (repos.length === 0 && !reposLoading && !reposIsError) {
      void fetchRepos();
    }
  }, [repos.length, reposLoading, reposIsError, fetchRepos]);

  useEffect(() => {
    if (reposCredentialMissing) {
      trackEvent("github_credential_missing_shown", { phase: analyticsPhase ?? "repo_selector" });
    }
  }, [reposCredentialMissing, analyticsPhase]);

  // Granting access happens on github.com, in another tab. Coming back to a
  // list that still omits the repo they just granted reads as "it didn't
  // work" — so re-fetch on return rather than making them reload the page.
  // Both events fire: visibilitychange covers a tab switch, focus covers
  // returning to the window without one.
  useEffect(() => {
    const refetchOnReturn = () => {
      if (document.visibilityState === "hidden") return;
      void fetchRepos();
      void refreshCredential();
    };
    window.addEventListener("focus", refetchOnReturn);
    document.addEventListener("visibilitychange", refetchOnReturn);
    return () => {
      window.removeEventListener("focus", refetchOnReturn);
      document.removeEventListener("visibilitychange", refetchOnReturn);
    };
  }, [fetchRepos, refreshCredential]);

  // A GitHub App token only lists repos of accounts the App is installed on.
  // With positive evidence of zero installations (an App credential, and the
  // control plane enumerated none) the list is empty by construction, and
  // installing is the one thing that can fill it — so it replaces the list
  // rather than sitting above a "No repositories found." row.
  const installIsPrimary =
    !reposCredentialMissing &&
    !reposLoading &&
    !reposIsError &&
    repos.length === 0 &&
    !!installUrl &&
    kind === "github_app" &&
    installations.length === 0;

  const filteredRepos = useMemo(() => {
    if (!search.trim()) return repos;
    const q = search.toLowerCase();
    return repos.filter(
      (r) =>
        r.fullName.toLowerCase().includes(q) ||
        r.description?.toLowerCase().includes(q) ||
        r.language?.toLowerCase().includes(q),
    );
  }, [repos, search]);

  const handleConnect = async () => {
    setConnecting(true);
    setError("");
    trackEvent("github_reconnect_clicked", { phase: analyticsPhase ?? "repo_selector" });
    const outcome = await connectGitHub({ returnTo: oauthReturnTo });
    if (outcome.kind === "redirecting") return;
    if (outcome.kind === "error") setError(outcome.message);
    if (outcome.kind === "connected") void fetchRepos();
    setConnecting(false);
  };

  const handleManualSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setManualError("");

    const parsed = parseGitHubRepoUrl(manualUrl);
    if (!parsed) {
      setManualError("Enter a GitHub URL like https://github.com/org/repo");
      return;
    }

    onSelect({
      ...parsed,
      defaultBranch: manualBranch.trim() || "main",
      description: "",
      private: false,
      language: "",
      updatedAt: "",
    });
  };

  return (
    <div className="space-y-3">
      {reposCredentialMissing && (
        <div className="rounded-lg border border-destructive/30 bg-destructive/10 p-4 space-y-3">
          <div className="space-y-1">
            <p className="text-sm font-semibold text-foreground">
              GitHub credential missing
            </p>
            <p className="text-xs text-muted-foreground">
              Reliant needs to connect to GitHub before it can list your repositories.
              This signs you in again; it doesn&apos;t change which repositories
              Reliant can see.
            </p>
          </div>
          <button
            type="button"
            onClick={handleConnect}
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
      )}

      {error && <p className="text-xs text-destructive-ink">{error}</p>}

      {/* Leads when there is nothing to pick from. An empty list caused by a
          narrow installation is indistinguishable from "you have no repos"
          unless we say so here, at the top, before the user concludes the
          picker is broken. */}
      {!reposCredentialMissing && !reposLoading && repos.length === 0 && (
        <ManageGitHubAccess
          installUrl={installUrl}
          installations={installations}
          // An empty list proves "nothing installed" only for an App token.
          installationsKnown={kind === "github_app"}
          variant="prominent"
          onNavigate={() =>
            trackEvent("github_manage_access_clicked", {
              phase: analyticsPhase ?? "repo_selector",
              placement: "empty_state",
            })
          }
        />
      )}

      <form
        onSubmit={handleManualSubmit}
        className="space-y-2 rounded-md border border-border/60 bg-background p-3"
      >
        <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_120px_auto]">
          <input
            type="text"
            placeholder="https://github.com/org/repo"
            value={manualUrl}
            onChange={(e) => {
              setManualUrl(e.target.value);
              setManualError("");
            }}
            className={cn(
              "min-w-0 rounded-md border border-input bg-card px-3 py-2 text-sm text-foreground",
              "placeholder:text-muted-foreground/50 focus:outline-none focus:ring-2 focus:ring-ring focus:border-primary/50",
            )}
          />
          <input
            type="text"
            placeholder="main"
            value={manualBranch}
            onChange={(e) => setManualBranch(e.target.value)}
            className={cn(
              "min-w-0 rounded-md border border-input bg-card px-3 py-2 text-sm text-foreground",
              "placeholder:text-muted-foreground/50 focus:outline-none focus:ring-2 focus:ring-ring focus:border-primary/50",
            )}
            aria-label="Branch"
          />
          <button
            type="submit"
            className={cn(
              "rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition-colors",
              "hover:bg-primary/90",
            )}
          >
            Use URL
          </button>
        </div>
        {manualError ? (
          <p className="text-xs text-destructive-ink">{manualError}</p>
        ) : (
          <p className="text-xs text-muted-foreground">
            Paste any GitHub repo URL your connected credential can access.
          </p>
        )}
      </form>

      {!installIsPrimary && (
        <>
          {/* Search */}
          <div className="relative">
            <svg
              className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground/50"
              fill="none"
              stroke="currentColor"
              viewBox="0 0 24 24"
            >
              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth={2}
                d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z"
              />
            </svg>
            <input
              type="text"
              placeholder="Search repositories"
              aria-label="Search repositories"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              className={cn(
                "w-full rounded-md py-2 pl-9 pr-3 text-sm transition-colors",
                "border border-input bg-background text-foreground placeholder:text-muted-foreground/70",
                "focus:outline-none focus:ring-2 focus:ring-ring focus:border-primary/50",
              )}
            />
          </div>

          {/* Repo list */}
          <div className="max-h-64 overflow-y-auto rounded-md border border-border bg-card">
            {reposError && !reposCredentialMissing && (
              <div className="flex items-center gap-2 border-b border-destructive/20 bg-destructive/5 px-3 py-2 text-xs text-destructive-ink">
                {reposError}
              </div>
            )}

            {!reposLoading && filteredRepos.length === 0 && (
              <div className="px-4 py-8 text-center text-sm text-muted-foreground">
                {search ? "No repos match your search." : "No repositories found."}
              </div>
            )}

            {filteredRepos.map((repo) => (
              <button
                key={repo.fullName}
                type="button"
                onClick={() => onSelect(repo)}
                className={cn(
                  "flex w-full items-start gap-3 border-b border-border px-3 py-2.5 text-left transition-colors last:border-b-0",
                  "hover:bg-muted/60 focus:outline-none focus-visible:bg-muted/60",
                )}
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-sm font-medium text-foreground">
                      {repo.fullName}
                    </span>
                    {repo.private && (
                      <span className="inline-flex items-center gap-0.5 rounded-full px-1.5 py-0.5 text-2xs font-medium text-muted-foreground ring-1 ring-inset ring-border">
                        <Lock className="w-2.5 h-2.5" aria-hidden="true" />
                        Private
                      </span>
                    )}
                  </div>
                  {repo.description && (
                    <p className="mt-0.5 truncate text-xs text-muted-foreground">
                      {repo.description}
                    </p>
                  )}
                  <div className="mt-1 flex items-center gap-3 text-xs text-muted-foreground/70">
                    {repo.language && <span>{repo.language}</span>}
                    {repo.defaultBranch && (
                      <span className="flex items-center gap-0.5">
                        <svg className="h-3 w-3" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                          <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M7 7h.01M7 3h5c.512 0 1.024.195 1.414.586l7 7a2 2 0 010 2.828l-7 7a2 2 0 01-2.828 0l-7-7A1.994 1.994 0 013 12V7a4 4 0 014-4z" />
                        </svg>
                        {repo.defaultBranch}
                      </span>
                    )}
                    {repo.updatedAt && (
                      <span>Updated {formatUpdated(repo.updatedAt)}</span>
                    )}
                  </div>
                </div>
              </button>
            ))}

            {reposLoading && (
              <div className="flex items-center justify-center py-4 text-sm text-muted-foreground">
                <svg className="mr-2 h-4 w-4 animate-spin" viewBox="0 0 24 24" fill="none">
                  <circle className="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" strokeWidth="4" />
                  <path className="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4z" />
                </svg>
                Loading repos...
              </div>
            )}
          </div>
        </>
      )}

      {/* Always present under a populated list. The user who is missing ONE
          repo out of twenty sees a normal-looking picker and has no reason to
          suspect a setting exists — this is the only thing that tells them. */}
      {repos.length > 0 && (
        <ManageGitHubAccess
          installUrl={installUrl}
          installations={installations}
          // Repos are on screen, so access demonstrably exists. Whatever the
          // installations list says, "no GitHub accounts connected" is false
          // here — this is the exact contradiction users reported seeing.
          installationsKnown={false}
          variant="footer"
          onNavigate={() =>
            trackEvent("github_manage_access_clicked", {
              phase: analyticsPhase ?? "repo_selector",
              placement: "list_footer",
            })
          }
        />
      )}
    </div>
  );
}
