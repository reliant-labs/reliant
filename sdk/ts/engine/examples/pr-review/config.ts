// The PR reviewer's configuration, read from the environment. Every secret
// stays in this object: nothing here is ever logged.

export interface PrReviewConfig {
  /** RELIANT_ENGINE_KEY: the app key (a service account's `rlat_` key). */
  engineKey: string;
  /** RELIANT_ENGINE_URL: Engine's base URL; unset is the SDK's default. */
  engineUrl: string | undefined;
  /** GITHUB_WEBHOOK_SECRET: the secret the GitHub App or repo webhook signs deliveries with. */
  githubWebhookSecret: string;
  /** RELIANT_WEBHOOK_SECRETS: the Engine endpoint's `whsec_` secrets; two during a rotation. */
  webhookSecrets: string[];
  /** PR_REVIEW_REPOS: the `owner/repo` allowlist. Each one is an end user, `github:<owner>/<repo>`. */
  repos: string[];
  /**
   * PR_REVIEW_GITHUB_CONNECTION: the id of the organization's GitHub connection the workflow reads and
   * posts with. The dogfood names the org's GitHub App installation, `controlplane:github-app:<id>`.
   */
  githubConnectionId: string;
  /** PR_REVIEW_WORKFLOW: the published workflow to start, default `pr-review` (`pr-review@prod` pins a label). */
  workflow: string;
  /** PR_REVIEW_DECIDERS: the comment author_association values that may decide, default OWNER,MEMBER. */
  deciders: string[];
  /** PR_REVIEW_GUIDANCE: extra reviewer instructions, passed as the workflow's review_guidance. */
  reviewGuidance: string | undefined;
  /** PR_REVIEW_PUBLIC_URL: where this server is reachable; setup registers `<url>/engine` with Engine. */
  publicUrl: string | undefined;
  /**
   * PR_REVIEW_SAMPLE_PERCENT: the share of pull requests reviewed, 0 to 100,
   * default 100. Decided per pull request, so every event of one agrees.
   */
  samplePercent: number;
}

/** What each entry point needs: the server handles both webhooks; setup only talks to Engine. */
export type ConfigRole = "server" | "setup";

// RELIANT_WEBHOOK_SECRETS is not required: setup.ts mints it, and setup needs
// the server's URL, which exists only once the server is deployed. Until it is
// set, /engine refuses every delivery (app.ts).
const REQUIRED: Record<ConfigRole, string[]> = {
  server: ["RELIANT_ENGINE_KEY", "GITHUB_WEBHOOK_SECRET", "PR_REVIEW_REPOS", "PR_REVIEW_GITHUB_CONNECTION"],
  setup: ["RELIANT_ENGINE_KEY", "PR_REVIEW_REPOS", "PR_REVIEW_PUBLIC_URL"],
};

/** A comma-separated list, trimmed, empty entries dropped. */
function list(value: string | undefined): string[] {
  return (value ?? "")
    .split(",")
    .map((s) => s.trim())
    .filter((s) => s !== "");
}

/**
 * The configuration in `env`. Throws one error naming every variable `role`
 * needs that is unset or empty.
 */
export function configFromEnv(env: Record<string, string | undefined>, role: ConfigRole = "server"): PrReviewConfig {
  const value = (name: string) => env[name]?.trim() || undefined;
  const missing = REQUIRED[role].filter((name) => list(value(name)).length === 0);
  if (missing.length > 0) {
    throw new Error(`pr-review: set ${missing.join(", ")} (see examples/pr-review/README.md)`);
  }
  const repos = list(value("PR_REVIEW_REPOS"));
  const bad = repos.filter((r) => !/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(r));
  if (bad.length > 0) throw new Error(`pr-review: PR_REVIEW_REPOS entries must be owner/repo, not ${bad.join(", ")}`);
  const sample = value("PR_REVIEW_SAMPLE_PERCENT") ?? "100";
  if (!/^\d+$/.test(sample) || Number(sample) > 100) {
    throw new Error(`pr-review: PR_REVIEW_SAMPLE_PERCENT must be an integer from 0 to 100, not ${sample}`);
  }
  return {
    engineKey: value("RELIANT_ENGINE_KEY")!,
    engineUrl: value("RELIANT_ENGINE_URL"),
    githubWebhookSecret: value("GITHUB_WEBHOOK_SECRET") ?? "",
    webhookSecrets: list(value("RELIANT_WEBHOOK_SECRETS")),
    repos,
    githubConnectionId: value("PR_REVIEW_GITHUB_CONNECTION") ?? "",
    workflow: value("PR_REVIEW_WORKFLOW") ?? "pr-review",
    deciders: list(value("PR_REVIEW_DECIDERS") ?? "OWNER,MEMBER").map((d) => d.toUpperCase()),
    reviewGuidance: value("PR_REVIEW_GUIDANCE"),
    publicUrl: value("PR_REVIEW_PUBLIC_URL")?.replace(/\/+$/, ""),
    samplePercent: Number(sample),
  };
}

/** The Engine end user a repository is: `github:<owner>/<repo>`. */
export function endUserFor(repo: string): string {
  return `github:${repo}`;
}
