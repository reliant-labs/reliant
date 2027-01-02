/**
 * What every surface that creates a workspace must agree on: how a typed name
 * becomes a branch, and which files a fresh checkout is given.
 */

/** Spaces are not legal in a branch name, so runs of them collapse to one hyphen. */
export function normalizeWorkspaceName(value: string): string {
  return value.trim().replace(/\s+/g, "-");
}

/**
 * What the create dialog pre-fills. Exact paths, so these are the `.env` and
 * `.env.local` at the workspace root — copied when present, skipped when not.
 * Nested ones (`api/.env`) must be added by path.
 */
export const DEFAULT_COPY_PATHS: readonly string[] = [".env", ".env.local"];

/**
 * Turn a path reported by one repo's `git status` — relative to THAT repo —
 * into a workspace-root path. A single-repo project's repo is the root, so
 * its paths pass through unchanged.
 */
export function repoPathToWorkspacePath(repoRelativePath: string, filePath: string): string {
  const prefix = repoRelativePath.replace(/^\.\/?/, "").replace(/\/+$/, "");
  return prefix === "" ? filePath : `${prefix}/${filePath}`;
}
