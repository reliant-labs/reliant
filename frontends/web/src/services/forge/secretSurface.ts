// Copyright (c) 2025 Reliant Labs

/**
 * The join: what the environment DECLARES against what the store HOLDS.
 *
 * This module exists because neither source is the whole truth, and the screen's
 * most useful row — "a workload needs this and nobody has ever set it" — is
 * visible in neither one alone:
 *
 *   forge (services/forge/secrets.ts)  knows which secrets a workload declares,
 *                                      by reading the KCL. It has no idea what
 *                                      the managed store contains.
 *   the managed store (secretStore.ts) knows which secrets exist and how many
 *                                      times each was written. It has no idea
 *                                      which of them anything actually uses.
 *
 * So a declared-but-unset secret is a row that exists in forge's list and not in
 * the store's, and an orphan is the reverse. Both are real states worth naming,
 * and both are invisible from one side.
 *
 * ── MODE IS THE LOAD-BEARING DISTINCTION ────────────────────────────────────
 *
 * The three provider situations are genuinely different products, not three
 * skins on one, and flattening them is how a UI teaches a dangerous falsehood.
 * The one that matters most:
 *
 *   EXTERNAL SECRETS MUST NOT OFFER A CREATE BUTTON. forge's ExternalSecrets is
 *   an inert marker — forge never sees those values, renders nothing, and
 *   validates nothing; the operator provisions the k8s Secret out of band. A
 *   create button there would appear to write a value that in fact went
 *   nowhere, or worse, would imply reliant is the system of record for a secret
 *   it has never held. The correct affordance is a sentence explaining where
 *   the value actually comes from.
 *
 * ── HOW MODE IS DECIDED ─────────────────────────────────────────────────────
 *
 * forge's provider string comes first. It now names four kinds — file,
 * external, hosted, none (internal/secrets/secrets.go) — and `hosted` is the
 * managed store: forge built its report by listing that store. Whether THIS
 * console can also read the store is a separate question, answered by
 * `storeAvailable` (which is only ever true when the env reported a
 * control-plane environment_id this console's control plane recognises — see
 * secretStore.ts managedStoreTarget). So:
 *
 *   hosted + readable      managed: the full versioned surface.
 *   hosted + not readable  managed-remote: forge says the store exists and
 *                          which declared names it holds, but this console
 *                          cannot reach it (never ensured, a different control
 *                          plane, or the store is down). Read-only, and the
 *                          header says which of those it is.
 *   none/unknown + readable  managed: an older forge that cannot name the
 *                          provider, fronting a store that answered.
 *
 * `external` stays subordinate to nothing: an environment that forge says is
 * external stays external even if a managed store happens to be reachable,
 * because forge's declaration is the thing that determines where the value is
 * actually read from at deploy time. Getting that precedence backwards would
 * offer a write into a store nothing reads.
 */

import type { ForgeSecretsReport } from "./secrets";
import { declarationsOf, presenceOf, providerKind, providerKindOf, secretEntries } from "./secrets";
import type { ForgeSecretDeclaration, SecretProviderKind } from "./secrets";
import type {
  ManagedSecretListing,
  ManagedSecretState,
  ManagedSecretSummary,
  SecretVersionAuthor,
} from "./secretStore";
import { managedSecretState } from "./secretStore";

// ── Mode ────────────────────────────────────────────────────────────────────

/**
 * Which secret product this environment is running.
 *
 *   managed   the hosted store. Full versioned surface: create, set, delete,
 *             undelete, destroy, history.
 *   managed-remote  the hosted store, as forge sees it, but not readable from
 *             this console. Read-only; `forge env secret set` is the write path.
 *   file      forge's gitignored YAML, dev/e2e only. Read-only HERE — the way
 *             you write one is `forge env secret set` on your own machine, and
 *             offering a web form that cannot reach that file would be a
 *             button that lies.
 *   external  declared, provisioned out of band. No create, by design.
 *   none      no store configured at all.
 */
export type SecretSurfaceMode = "managed" | "managed-remote" | "file" | "external" | "none";

export function surfaceMode(
  report: ForgeSecretsReport | null | undefined,
  storeAvailable: boolean
): SecretSurfaceMode {
  const kind = providerKind(report);

  // External wins over reachability. See the header: forge's declaration is
  // what decides where the value is read at deploy time, so a reachable
  // managed store does not make an external environment writable.
  if (kind === "external") return "external";
  // rendered resolves from the env's local file store, so it has the file
  // surface's write path (`forge env secret set`), never a browser write.
  if (kind === "file" || kind === "rendered") return "file";
  if (kind === "hosted") return storeAvailable ? "managed" : "managed-remote";

  // `none` and `unknown`: an older forge that cannot name the hosted
  // provider, fronting a store that nonetheless answered.
  return storeAvailable ? "managed" : "none";
}

/** Whether this mode can write a value from the browser at all. */
export function modeSupportsWrite(mode: SecretSurfaceMode): boolean {
  return mode === "managed";
}

export function modeLabel(mode: SecretSurfaceMode): string {
  switch (mode) {
    case "managed":
      return "Managed store";
    case "managed-remote":
      return "Managed store · read-only";
    case "file":
      return "Local file store";
    case "external":
      return "External secret manager";
    default:
      return "No store configured";
  }
}

/**
 * One sentence on where values live and who puts them there. This is the text
 * that stands in for a create button when there is not going to be one, so it
 * has to answer "then how DO I set this" rather than just refusing.
 */
export function modeExplanation(mode: SecretSurfaceMode, envKind?: string): string {
  switch (mode) {
    case "managed":
      // A self-managed environment runs on the customer's own cluster, and
      // its values reach pods through External Secrets reading this same
      // store — not through a deploy the platform runs. Saying "fetched at
      // deploy time" there would describe a delivery that does not happen.
      if (envKind === "self_managed") {
        return "Values live in the managed store. Your cluster reads them through External Secrets, so a new version reaches its workloads without a deploy from here. You can set them here; you cannot read them back.";
      }
      return "Values live in the managed store and are fetched at deploy time over an authenticated channel. You can set them here; you cannot read them back.";
    case "managed-remote":
      return "Values live in this environment's managed store on its control plane. This console cannot write to it — set them with `forge env secret set`.";
    case "file":
      return "Values live in a gitignored file on your own machine, for local development only. Set them with `forge env secret set` — reliant cannot reach that file from here.";
    case "external":
      return "An external secret manager holds these values and they are provisioned out of band. Forge never sees them, so there is nothing for reliant to create or read.";
    default:
      return "This environment has no secret store configured, so nothing holds a value for it yet.";
  }
}

// ── The joined row ──────────────────────────────────────────────────────────

/**
 * What one row on the screen IS.
 *
 * `declared-unset` is the row this whole module exists to produce, and it is
 * distinct from `orphan` in both directions of failure:
 *
 *   declared-unset  a workload asks for it; the store has never held it. This
 *                   is the one that breaks a deploy, and it is the row a user
 *                   came to this screen to find.
 *   orphan          the store holds it; nothing declares it. Nothing injects
 *                   it anywhere, so it is dead weight rather than a failure —
 *                   usually a renamed env var or a removed workload.
 *   declared-unread a workload asks for it and THIS CONSOLE could not read
 *                   the store (not hosted, never deployed, another control
 *                   plane, or unreachable) — and forge did not observe it
 *                   either way. Whether it is set is NOT KNOWN. It must never
 *                   render as declared-unset: that turns "we could not look"
 *                   into the one red state on the screen, beside a sentence
 *                   saying deploys will fail.
 *   declared-present  the store could not be read here, but forge's own
 *                   report observed a value (`present: true`). Set, with no
 *                   version detail — only the store has that.
 *   declared-elsewhere  the declaration itself says the value does NOT live
 *                   in the managed store: its provider is `external` (a
 *                   Kubernetes Secret provisioned in the cluster, such as a
 *                   forge.ExternalSecret prerequisite) or a local file. The
 *                   store holding nothing for it is the expected state, not a
 *                   blocker, and a write here would land where nothing reads
 *                   it — its name is often a Kubernetes Secret name the store
 *                   cannot even key on. So it is never "Not set" and never
 *                   settable from this surface.
 */
export type SecretRowOrigin =
  | "declared"
  | "declared-unset"
  | "declared-unread"
  | "declared-present"
  | "declared-elsewhere"
  | "orphan";

export interface SecretSurfaceRow {
  name: string;
  origin: SecretRowOrigin;
  /** Present only when the managed store holds a record for this name. */
  summary: ManagedSecretSummary | null;
  /** Managed state, or null when there is no managed record to have a state. */
  state: ManagedSecretState | null;
  /** Which workloads ask for this. Coordinates, never contents. */
  declaredBy: ForgeSecretDeclaration[];
  /**
   * Where the declaration says the value lives, for `declared-elsewhere`
   * rows: `external`, `file` or `rendered`. Absent on every other origin.
   */
  provider?: SecretProviderKind;
}

/**
 * Whether a declared secret's provider puts its value outside the managed
 * store. Only KNOWN non-store providers count: `hosted` is the store, and
 * `none`/`unknown` (an older forge, or no provider declared) keep the join's
 * existing reading rather than guessing.
 */
function providerIsOutsideStore(kind: SecretProviderKind): boolean {
  return kind === "external" || kind === "file" || kind === "rendered";
}

/**
 * Join forge's declarations with the managed store's records.
 *
 * Both sides are optional and the function is total: a screen that has forge's
 * answer but not the store's (or the reverse) still renders every row it can
 * justify, rather than waiting for both and showing nothing. That matters
 * because the two come from different backends with different failure modes,
 * and one being down should degrade the screen, not blank it.
 */
export function joinSecretRows(
  report: ForgeSecretsReport | null | undefined,
  managed: ManagedSecretSummary[] | null | undefined,
  /**
   * Whether the store's answer (`managed`) is a real reading. False means the
   * empty list is "could not look", not "holds nothing", and a declared row
   * with no store record falls back to forge's own observation. Defaults to
   * true so a caller that has a readable store keeps the strict join.
   */
  storeReadable = true
): SecretSurfaceRow[] {
  const byName = new Map<string, ManagedSecretSummary>();
  for (const summary of managed ?? []) byName.set(summary.name, summary);

  const rows: SecretSurfaceRow[] = [];
  const seen = new Set<string>();

  // Declared secrets first — they are the ones with a consumer, and therefore
  // the ones whose absence is a problem rather than a curiosity.
  for (const entry of secretEntries(report)) {
    seen.add(entry.name);
    const summary = byName.get(entry.name) ?? null;
    const presence = presenceOf(report, entry);
    // The secret's own provider beats the report's: one env can declare a
    // managed-store secret beside an in-cluster forge.ExternalSecret.
    const provider = entry.provider ? providerKindOf(entry.provider) : providerKind(report);
    const elsewhere = !summary && providerIsOutsideStore(provider);
    const origin: SecretRowOrigin = summary
      ? "declared"
      : elsewhere
        ? // forge's own observation still counts where it has one (a file
          // store it read); otherwise the store's silence means nothing.
          presence === "present"
          ? "declared-present"
          : presence === "missing"
            ? "declared-unset"
            : "declared-elsewhere"
        : storeReadable
          ? "declared-unset"
          : presence === "present"
            ? "declared-present"
            : presence === "missing"
              ? "declared-unset"
              : "declared-unread";
    rows.push({
      name: entry.name,
      origin,
      summary,
      state: summary ? managedSecretState(summary) : null,
      declaredBy: declarationsOf(entry),
      ...(origin === "declared-elsewhere" ? { provider } : {}),
    });
  }

  // Then whatever the store holds that nothing declares.
  for (const summary of managed ?? []) {
    if (seen.has(summary.name)) continue;
    rows.push({
      name: summary.name,
      origin: "orphan",
      summary,
      state: managedSecretState(summary),
      declaredBy: [],
    });
  }

  return rows.sort((a, b) => a.name.localeCompare(b.name));
}

/**
 * The stat strip's numbers, derived from the ROWS rather than counted
 * independently.
 *
 * Same discipline as services/forge/secrets.ts's missingNames: a headline
 * number computed by a separate path can disagree with the rows underneath it,
 * and when it does, the number is what the reader believes. Deriving it from
 * the rendered rows makes that class of bug unrepresentable.
 */
export interface SecretSurfaceTally {
  total: number;
  set: number;
  /** Declared with no value anywhere. The number that means "this will not deploy". */
  unset: number;
  /** Soft-deleted or destroyed — present in history, not live. */
  inactive: number;
  orphans: number;
  /** Declared, and neither this console nor forge could say whether it is set. */
  unknown: number;
  /** Declared with its value outside the managed store (in the cluster, or a local file). */
  elsewhere: number;
}

export function tallyRows(rows: SecretSurfaceRow[]): SecretSurfaceTally {
  const tally: SecretSurfaceTally = {
    total: rows.length,
    set: 0,
    unset: 0,
    inactive: 0,
    orphans: 0,
    unknown: 0,
    elsewhere: 0,
  };
  for (const row of rows) {
    if (row.origin === "orphan") tally.orphans += 1;
    if (row.origin === "declared-unset") {
      tally.unset += 1;
      continue;
    }
    if (row.origin === "declared-unread") {
      tally.unknown += 1;
      continue;
    }
    if (row.origin === "declared-elsewhere") {
      tally.elsewhere += 1;
      continue;
    }
    if (row.origin === "declared-present") {
      tally.set += 1;
      continue;
    }
    if (row.state === "set") tally.set += 1;
    else if (row.state === "deleted" || row.state === "destroyed" || row.state === "tombstoned") {
      tally.inactive += 1;
    }
  }
  return tally;
}

// ── Row presentation vocabulary ─────────────────────────────────────────────

/** Where a value outside the managed store lives, as a status. */
export function outsideStoreLabel(provider: SecretProviderKind | string | undefined): string {
  const kind = typeof provider === "string" ? providerKindOf(provider) : provider;
  return kind === "file" || kind === "rendered" ? "Local file store" : "Provided in-cluster";
}

/**
 * What a declared-elsewhere row is and how its value gets set, in place of a
 * set button. `forge env deploy` refuses to apply while a declared in-cluster
 * Secret is absent, so the sentence names that check as well as the command.
 */
export function outsideStoreExplanation(name: string, env: string, provider: SecretProviderKind | undefined): string {
  if (provider === "file" || provider === "rendered") {
    return `This environment reads ${name} from a gitignored file on your own machine, not from the managed store, so it cannot be set here. Set it with \`forge env secret set ${env}\`.`;
  }
  return `${name} is a Kubernetes Secret this environment declares as provisioned outside Reliant: forge does not create it and the managed store does not hold it, so it cannot be set here. Create or rotate it in the cluster, for example \`kubectl create secret generic ${name} --namespace <namespace> --from-literal=<key>=<value>\`. \`forge env deploy\` checks it exists before applying.`;
}

export function rowStatusLabel(row: SecretSurfaceRow): string {
  if (row.origin === "declared-unset") return "Not set";
  if (row.origin === "declared-unread") return "Not known";
  if (row.origin === "declared-elsewhere") return outsideStoreLabel(row.provider);
  if (row.origin === "declared-present") return "Set";
  switch (row.state) {
    case "set":
      return "Set";
    case "deleted":
      return "Deleted";
    case "destroyed":
      return "Destroyed";
    case "tombstoned":
      return "No versions";
    default:
      return "Unknown";
  }
}

/**
 * The status dot's variant.
 *
 * `declared-unset` is the only `error`, and that is the point: it is the single
 * state on this screen that will actually stop a deploy. A soft-deleted secret
 * is a deliberate act with an undo, and painting it red next to a genuine
 * blocker would flatten the one distinction the reader needs.
 */
export function rowStatusVariant(
  row: SecretSurfaceRow
): "success" | "warning" | "danger" | "neutral" {
  if (row.origin === "declared-unset") return "danger";
  if (row.origin === "declared-present") return "success";
  // Not known is neutral — never the error dot, which would claim a blocker
  // nobody observed. Same for a value that lives outside this store.
  if (row.origin === "declared-unread" || row.origin === "declared-elsewhere") return "neutral";
  switch (row.state) {
    case "set":
      return "success";
    case "deleted":
    case "tombstoned":
      return "warning";
    case "destroyed":
      return "neutral";
    default:
      return "neutral";
  }
}

// ── Protection (design D6) ──────────────────────────────────────────────────

/**
 * Whether changes here need a step-up, and until when the caller holds one.
 *
 * `grantUntil` is non-null ONLY while the grant is live: an expired grant is
 * the same as none, and a countdown that reached zero and stayed on screen
 * would tell the user they could still write.
 */
export interface SecretProtection {
  protected: boolean;
  /** Epoch ms the caller's grant ends, or null when none is live. */
  grantUntil: number | null;
}

/**
 * Two sources for the grant, and the later wins. The listing's
 * `stepUpValidUntil` is the server's word as of the last read; the dialog's
 * own CompleteStepUp answer arrives before the refetch does. Either alone
 * would flash "locked" for the moment between the two.
 */
export function protectionOf(
  listing: Pick<ManagedSecretListing, "protected" | "stepUpValidUntil"> | null | undefined,
  localGrantUntil: number | null,
  now: number
): SecretProtection {
  if (!listing?.protected) return { protected: false, grantUntil: null };
  const listed = listing.stepUpValidUntil ? Date.parse(listing.stepUpValidUntil) : NaN;
  const candidates = [Number.isFinite(listed) ? listed : null, localGrantUntil].filter(
    (t): t is number => t !== null && t > now
  );
  return { protected: true, grantUntil: candidates.length > 0 ? Math.max(...candidates) : null };
}

/**
 * Who wrote a version, as a phrase that follows "by". Null is "not
 * recorded", said as such: a blank would read as "nobody".
 */
export function authorLabel(setBy: SecretVersionAuthor | null): string {
  if (!setBy) return "author not recorded";
  switch (setBy.kind) {
    case "user":
      return setBy.email ? setBy.email : "a signed-in user";
    case "token":
      return "an automation token";
    case "platform":
      return "the platform (generated)";
    default:
      return "author not recorded";
  }
}
