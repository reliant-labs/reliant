// Copyright (c) 2026 Reliant Labs

/**
 * Where a new project's folder goes, and what it is called.
 *
 * Every path here is on the machine that will hold the project, which may run
 * a different OS than this browser: nothing assumes a separator, and nothing
 * sends one machine's kind of path to another. A cloud machine has one projects
 * folder (lib/cloudProjectPath); a person's own computer uses Projects under
 * its home folder, which only that machine can name.
 *
 * Pure, and light on imports: OnboardingFlow/defaultProject.ts uses it from
 * the import graph the project selector is in.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { basename, dirname, isAbsolutePath, joinPath } from "@/lib/pathUtils";

/** The folder a project gets when the person names nothing. */
export const UNNAMED_PROJECT_FOLDER = "my-app";

const MAX_FOLDER_NAME = 48;

/** Names Windows refuses for a folder, with or without an extension. */
const WINDOWS_RESERVED = /^(con|prn|aux|nul|com\d|lpt\d)(\.|$)/;

/**
 * `name` as a folder name every OS accepts; "" when nothing of it can be one.
 * The project keeps the name as typed: only the folder is rewritten.
 */
export function folderNameFor(name: string): string {
  const slug = name
    .normalize("NFKD")
    .replace(/[\u0300-\u036f]/g, "")
    .normalize("NFC")
    .toLowerCase()
    .replace(/[^\p{L}\p{M}\p{N}._]+/gu, "-")
    .replace(/^[-.]+/, "")
    .slice(0, MAX_FOLDER_NAME)
    // Windows drops a trailing dot, so the folder would not be the one asked for.
    .replace(/[-.]+$/, "");
  return WINDOWS_RESERVED.test(slug) ? `${slug.replace(/\./g, "-")}-project` : slug;
}

/** `base`, else `base-2`, `base-3`… — the first not in `taken` (lower case). */
function freeName(base: string, taken: ReadonlySet<string>): string {
  if (!taken.has(base)) return base;
  let n = 2;
  while (taken.has(`${base}-${n}`)) n += 1;
  return `${base}-${n}`;
}

/**
 * The folder for a project named `typed` (possibly ""). With no name, another
 * project's name is avoided too: two projects both called my-app could not be
 * told apart.
 */
export function newFolderName(
  typed: string,
  taken: ReadonlySet<string>,
  projectNames: ReadonlyArray<string> = [],
): string {
  if (typed.trim()) return freeName(folderNameFor(typed) || UNNAMED_PROJECT_FOLDER, taken);
  return freeName(UNNAMED_PROJECT_FOLDER, new Set([...taken, ...projectNames.map((n) => n.toLowerCase())]));
}

function comparable(path: string): string {
  return path.replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
}

/**
 * The names a new folder in `parent` must not use: what is in it, and the
 * folder of any project recorded there (the server attaches or refuses a path
 * that is already a project's, even when the folder is gone). Lower case:
 * macOS and Windows treat Foo and foo as one folder.
 */
export function takenNames(
  parent: string,
  entries: ReadonlyArray<string>,
  projectPaths: ReadonlyArray<string>,
): Set<string> {
  const here = comparable(parent);
  const taken = new Set(entries.map((name) => name.toLowerCase()));
  for (const path of projectPaths) {
    if (comparable(dirname(path)) === here) taken.add(basename(path).toLowerCase());
  }
  return taken;
}

/** Projects under the home folder a machine reported; null when it reported no usable one. */
export function projectsFolderIn(home: string | undefined): string | null {
  return home && isAbsolutePath(home) ? joinPath(home, "Projects") : null;
}

/** `~/x` as typed, on the machine whose home folder is `home`. */
export function expandHome(path: string, home: string | undefined): string {
  const rest = /^~(?:[\\/]+(.*))?$/.exec(path);
  if (!rest || !home) return path;
  return rest[1] ? joinPath(home, rest[1]) : home;
}

/** A listing refused because the folder is not there yet (not because the machine is gone). */
export function isMissingFolderError(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.NotFound && !/^machine\b/i.test(err.rawMessage);
}

/**
 * The names in a listing of the machine that was asked for. A server too old to
 * honour daemonId lists the default machine and echoes nothing: its names say
 * nothing about the chosen machine's disk.
 */
export function listedNames(
  listing: { daemonId?: string; entries: ReadonlyArray<{ name: string }> },
  daemonId: string,
): string[] {
  if (listing.daemonId !== daemonId) {
    throw new Error("This Reliant server cannot browse that machine yet. Update the server.");
  }
  return listing.entries.map((entry) => entry.name);
}
