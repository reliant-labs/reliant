// Copyright (c) 2025 Reliant Labs

/**
 * The managed secret store's screen body. "secrets tables are fucking ugly" —
 * this is the replacement.
 *
 * ── WHAT "VERCEL" MEANT, CONCRETELY, IN THIS FILE ───────────────────────────
 *
 * Every one of these is a decision that the previous table got the other way
 * round:
 *
 *   - ONE surface, not a stack of slabs. The table sits on a single bordered
 *     card. The detail panel replaces it rather than appearing beside it, so
 *     there is never a card inside a card.
 *   - Hairline borders, no fills. Row separation is a 1px divide, not a striped
 *     or tinted background. Nothing on this screen has a colored row.
 *   - Status is a small dot plus plain text, never a filled pill. Four states
 *     with four dots reads at a glance; four pills is four blocks of colour
 *     fighting the secret names for attention.
 *   - THE ACCENT IS SPENT ONCE — on the primary "Add secret" button. Nothing
 *     else on this screen is accent-coloured. That is what makes the one thing
 *     the user came here to do findable without a legend pointing at it.
 *   - Few type sizes: sm for content, xs for metadata, one semibold heading.
 *   - Monospace STRICTLY for identifiers — secret names, env names, version
 *     numbers. Never the headings, never the prose, never the counts. A
 *     monospaced count is the tell of a table that thinks everything is data.
 *
 * ── WHY NOT forge's data_table COMPONENT ────────────────────────────────────
 *
 * It was the obvious choice and it is the wrong one HERE. data_table brings
 * sorting affordances, a selection column and a pagination footer — chrome that
 * earns its place on an unbounded admin list and actively misinforms on this
 * one. A project has a handful of secrets, all of them fetched, so a "Rows per
 * page: 10" footer beneath six rows tells the reader the list is truncated when
 * it is complete. The component's own docstring makes this same point about its
 * footer. What remains after removing all of that is a list, so this renders a
 * list.
 *
 * ── EVERY STATE IS DESIGNED, NOT INHERITED ──────────────────────────────────
 *
 * Empty, unavailable, read-only-provider and populated are four different
 * screens, and the three non-populated ones are where a scaffold normally
 * leaves a spinner or a shrug. Each gets one calm sentence and, where there is
 * something to do, exactly one action.
 */

import { useMemo } from "react";
import { AlertTriangle, ArrowLeft, ExternalLink, KeyRound, Lock, LockOpen, Plus } from "lucide-react";

import { ProjectEmptyCtaRow } from "@/components/EmptyState/ProjectEmptyCta";

/**
 * The tenant-facing secrets documentation. Declared here, beside its one use,
 * rather than in a shared constants module: it is a fact about this surface,
 * and a shared link table is where dead links go to hide.
 */
const SECRETS_DOCS_URL = learnUrl("secrets");

import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import Status from "@/components/forge-ui/status";
import { cn } from "@/lib/utils";
import type { ForgeSecretsReport } from "@/services/forge/secrets";
import type { ManagedSecretSummary, ManagedStoreAvailability } from "@/services/forge/secretStore";
import { availabilityExplanation, managedSecretStateExplanation } from "@/services/forge/secretStore";
import {
  joinSecretRows,
  modeExplanation,
  modeLabel,
  modeSupportsWrite,
  outsideStoreExplanation,
  protectionOf,
  rowStatusLabel,
  rowStatusVariant,
  tallyRows,
  type SecretSurfaceMode,
  type SecretSurfaceRow,
} from "@/services/forge/secretSurface";

import { formatCountdown } from "@/services/forge/stepUp";

import { Ago } from "../Releases/releaseParts";
import { SecretVersionHistory } from "./SecretVersionHistory";
import { useNow } from "./useStepUpGate";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import type { ManagedSecretVersion } from "@/services/forge/secretStore";
import { learnUrl } from "@/lib/learnLinks";

export interface ManagedSecretsViewProps {
  env: string;
  mode: SecretSurfaceMode;
  availability: ManagedStoreAvailability;
  /** forge's declaration report — which secrets the env's workloads ask for. */
  report: ForgeSecretsReport | null;
  managed: ManagedSecretSummary[];
  isLoading: boolean;

  /** Detail panel state, lifted so the URL can own it. */
  selectedName: string | null;
  onSelect: (name: string | null) => void;
  versions: ManagedSecretVersion[];
  versionsLoading: boolean;

  onAdd: () => void;
  onSet: (row: SecretSurfaceRow) => void;
  onDelete: (name: string, version: number) => void;
  onUndelete: (name: string, version: number) => void;
  onDestroy: (name: string, version: number) => void;
  pendingVersion: number | null;

  /** The environment's kind (persistent, self_managed, …), for the store sentence. */
  envKind?: string;
  /**
   * Whether changes need a step-up (design D6), and the caller's grant: the
   * listing's word and the dialog's own, merged by protectionOf. Absent means
   * not protected.
   */
  protection?: {
    protected: boolean;
    stepUpValidUntil?: string;
    localGrantUntil: number | null;
  };
  /** Start a step-up ahead of any change. */
  onUnlock?: () => void;
  /** Why the last delete/undelete/destroy failed, in a sentence; null when it did not. */
  actionError?: string | null;
  /**
   * Names whose own store could not be read although the surface's could:
   * over a set of apps (hooks/appSet.tsx) one member's store failed while
   * the others answered. What such a name declares is not known, never
   * "Not set", and nothing offers to write it.
   */
  unread?: ReadonlySet<string>;
}

/** A row whose own store could not be read (`unread`): not known, whatever the surface's availability says. */
function unreadRow(row: SecretSurfaceRow, unread: ReadonlySet<string> | undefined): SecretSurfaceRow {
  return unread?.has(row.name) && !row.summary && row.origin === "declared-unset" ? { ...row, origin: "declared-unread" } : row;
}

/** The status words of a row: a row whose own store failed says so. */
function statusLabel(row: SecretSurfaceRow, unread: ReadonlySet<string> | undefined): string {
  return row.origin === "declared-unread" && unread?.has(row.name) ? "Couldn't be read" : rowStatusLabel(row);
}

/**
 * Whether a value can be written from HERE — mode AND availability, not mode
 * alone (#353, design §10).
 *
 * `modeSupportsWrite` answers the provider question: a file store or an
 * external manager has no browser write path, whatever the store says. But
 * `managed` mode is also reached with NO control-plane row behind it
 * (`not-ensured`, `provider-unknown`), and a write needs that row: it is what
 * the managed store is keyed on, and creating it means stating the
 * environment's IMMUTABLE kind, which only forge's render can do.
 *
 * Deciding on mode alone put an "Add secret" button beside the sentence
 * saying the environment had not been built — an affordance whose only
 * possible implementation was to guess the kind. Both halves are required, so
 * the button and the sentence can no longer contradict each other.
 */
function canWriteHere(mode: SecretSurfaceMode, availability: ManagedStoreAvailability): boolean {
  if (!modeSupportsWrite(mode)) return false;
  return availability !== "not-ensured" && availability !== "provider-unknown";
}

export function ManagedSecretsView(props: ManagedSecretsViewProps) {
  const { env, mode, availability, report, managed, isLoading, selectedName, onSelect, unread } = props;

  // "Holds nothing" is a real reading in exactly two cases, and they are
  // different in kind. `available` means we looked and the store was empty.
  // `not-ensured` means the environment has no control-plane row at all —
  // there is nothing that COULD hold a value, so every declared secret is
  // genuinely unset rather than unknown, and saying "Not set" is honest.
  //
  // Every other availability means this console could not look, and the join
  // falls back to forge's own observation rather than painting every declared
  // secret as a red "Not set" blocker on no evidence.
  // `provider-unknown` is NOT in this set: with no control-plane row the
  // store cannot be holding anything for the env, but forge could not say
  // which secrets the env declares or where they live, so there are no
  // declared rows to call "Not set" in the first place.
  const storeReadable = availability === "available" || availability === "not-ensured";
  const rows = useMemo(
    () => joinSecretRows(report, managed, storeReadable).map((row) => unreadRow(row, unread)),
    [report, managed, storeReadable, unread]
  );
  const tally = useMemo(() => tallyRows(rows), [rows]);
  const canWrite = canWriteHere(mode, availability);

  const selected = selectedName ? rows.find((r) => r.name === selectedName) ?? null : null;

  // The detail view REPLACES the list rather than sitting beside it. A split
  // pane at this width means two cramped columns; a replace means each screen
  // gets the whole width and the back affordance is unambiguous.
  if (selected) {
    return <SecretDetail {...props} row={selected} onBack={() => onSelect(null)} />;
  }

  return (
    <div className="space-y-5" data-testid="managed-secrets">
      <StoreHeader
        env={env}
        envKind={props.envKind}
        mode={mode}
        availability={availability}
        tally={tally}
        canWrite={canWrite}
        onAdd={props.onAdd}
        protection={canWrite ? props.protection : undefined}
        onUnlock={props.onUnlock}
      />

      {isLoading ? (
        <SecretListSkeleton />
      ) : rows.length === 0 ? (
        <EmptyState mode={mode} availability={availability} canWrite={canWrite} onAdd={props.onAdd} />
      ) : (
        <SecretList rows={rows} onSelect={onSelect} unread={unread} />
      )}
    </div>
  );
}

// ── Header ──────────────────────────────────────────────────────────────────

/**
 * The store line and the counts.
 *
 * This is where the "worst legend ever" used to be — three prose boxes across
 * the top of the page to show three numbers. What replaced it: one sentence
 * naming the provider, and a compact inline count strip. The counts are
 * plain text at one size, separated by hairlines, not cards.
 *
 * `unset` is the only count that ever takes a colour, and only when it is
 * non-zero, because it is the only one that means something is broken.
 */
function StoreHeader({
  env,
  envKind,
  mode,
  availability,
  tally,
  canWrite,
  onAdd,
  protection,
  onUnlock,
}: {
  env: string;
  envKind?: string;
  mode: SecretSurfaceMode;
  availability: ManagedStoreAvailability;
  tally: ReturnType<typeof tallyRows>;
  canWrite: boolean;
  onAdd: () => void;
  protection?: ManagedSecretsViewProps["protection"];
  onUnlock?: () => void;
}) {
  const lock = useObsReadOnly();
  return (
    <div className="flex flex-wrap items-start justify-between gap-4">
      <div className="space-y-1.5">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="text-sm font-semibold text-ink">{modeLabel(mode)}</h2>
          <span className="font-mono text-xs text-ink-muted">{env}</span>
          {protection?.protected && <ProtectedBadge />}
        </div>
        <p className="max-w-2xl text-xs leading-relaxed text-ink-muted">
          {/* A reason there is no lookup outranks the mode sentence: it is the
              more specific answer to "why can I not set this here". */}
          <WithCode text={availabilityExplanation(availability) ?? modeExplanation(mode, envKind)} />
        </p>

        {/* Read-only (the demo): nothing to confirm ahead of, so no "Confirm now". */}
        {protection?.protected && <ProtectionLine protection={protection} onUnlock={lock.readOnly ? undefined : onUnlock} />}

        {/* The one documentation link on this surface. It sits under the
            explanation rather than beside the heading because it is the
            follow-up to that sentence — "and here is the longer answer" —
            not a second navigation target competing with it. */}
        <p className="text-xs text-ink-muted">
          <a
            href={SECRETS_DOCS_URL}
            target="_blank"
            rel="noreferrer"
            data-testid="secrets-docs-link"
            className="inline-flex items-center gap-1 text-ink underline underline-offset-2 hover:text-primary-ink"
          >
            How secrets work
            <ExternalLink className="h-3 w-3" aria-hidden="true" />
          </a>
          <span className="ml-1.5">
            — setting them before your first deploy, how they reach your workloads, and why a value
            can never be read back.
          </span>
        </p>

        {tally.total > 0 && (
          <div className="flex items-center gap-3 pt-1 text-xs text-ink-muted">
            <Count label="total" value={tally.total} />
            <Divider />
            <Count label="set" value={tally.set} />
            {tally.unset > 0 && (
              <>
                <Divider />
                {/* The one count that can take colour, and only when it matters. */}
                <Count label="not set" value={tally.unset} tone="danger" />
              </>
            )}
            {tally.inactive > 0 && (
              <>
                <Divider />
                <Count label="inactive" value={tally.inactive} />
              </>
            )}
            {tally.unknown > 0 && (
              <>
                <Divider />
                <Count label="not known" value={tally.unknown} />
              </>
            )}
            {tally.elsewhere > 0 && (
              <>
                <Divider />
                <Count label="outside this store" value={tally.elsewhere} />
              </>
            )}
          </div>
        )}
      </div>

      {/* The accent, spent once. */}
      {canWrite && (
        <button
          type="button"
          onClick={onAdd}
          disabled={lock.readOnly}
          title={lock.readOnly ? lock.reason : undefined}
          data-testid="add-secret"
          className={cn(
            "inline-flex shrink-0 items-center gap-1.5 rounded-md px-3 py-1.5 text-sm font-medium",
            "bg-primary text-primary-foreground transition-colors hover:bg-primary/90 disabled:cursor-not-allowed disabled:opacity-50"
          )}
        >
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          Add secret
        </button>
      )}
      <ProjectEmptyCtaRow deploy="chat" learn="secrets" className="justify-center" testId="secrets-empty-cta" />
    </div>
  );
}

/**
 * The protected-environment badge. Outlined, never filled: the accent is
 * spent on "Add secret", and a filled chip would compete with it. The lock is
 * the signal; the word says what it means.
 */
function ProtectedBadge() {
  return (
    <span
      data-testid="secrets-protected-badge"
      title="Changes need org admin and a one-time code from your email"
      className="inline-flex items-center gap-1 rounded-md border border-border px-1.5 py-0.5 text-2xs font-medium text-ink"
    >
      <Lock className="h-3 w-3" aria-hidden="true" />
      Protected
    </span>
  );
}

/**
 * What protection means for THIS user right now: locked, with the way to
 * confirm ahead of time; or unlocked, counting down.
 *
 * It owns its clock, so a ticking countdown re-renders one line rather than
 * the whole table every second. The countdown reaching zero flips it back to
 * locked by itself — a stale "unlocked" would promise a write the server will
 * refuse.
 */
function ProtectionLine({
  protection,
  onUnlock,
}: {
  protection: NonNullable<ManagedSecretsViewProps["protection"]>;
  onUnlock?: () => void;
}) {
  const now = useNow(true);
  const { grantUntil } = protectionOf(protection, protection.localGrantUntil, now);

  if (grantUntil !== null) {
    return (
      <p className="flex items-center gap-1.5 text-xs text-ink-muted" data-testid="secrets-step-up-live">
        <LockOpen className="h-3 w-3 text-success-ink" aria-hidden="true" />
        <span>
          Confirmed — you can change secrets here for{" "}
          <span className="tabular-nums text-ink" data-testid="secrets-step-up-countdown">
            {formatCountdown(grantUntil - now)}
          </span>
          . This also covers <code className="font-mono text-ink">forge env secret set</code> from your
          machine.
        </span>
      </p>
    );
  }
  return (
    <p className="text-xs text-ink-muted" data-testid="secrets-step-up-locked">
      Changes here need a one-time code from your email, and are allowed for 15 minutes after you
      confirm.{" "}
      {onUnlock && (
        <button
          type="button"
          onClick={onUnlock}
          data-testid="secrets-unlock"
          className="text-ink underline underline-offset-2 hover:text-primary-ink"
        >
          Confirm now
        </button>
      )}
    </p>
  );
}

/**
 * Renders `backticked` spans of a sentence as inline code, so a command the
 * reader has to type is visibly a command. The sentences live in the service
 * layer as plain strings; this is the one place they become markup.
 */
function WithCode({ text }: { text: string }) {
  return (
    <>
      {text.split(/(`[^`]+`)/g).map((part, i) =>
        part.startsWith("`") && part.endsWith("`") ? (
          <code key={i} className="font-mono text-ink">
            {part.slice(1, -1)}
          </code>
        ) : (
          <span key={i}>{part}</span>
        )
      )}
    </>
  );
}

/** Counts are prose, not data — deliberately NOT monospace. */
function Count({ label, value, tone }: { label: string; value: number; tone?: "danger" }) {
  return (
    <span>
      <span className={cn("font-medium", tone === "danger" ? "text-danger-ink" : "text-ink")}>
        {value}
      </span>{" "}
      {label}
    </span>
  );
}

function Divider() {
  return <span aria-hidden="true" className="h-3 w-px bg-border" />;
}

// ── List ────────────────────────────────────────────────────────────────────

type SecretListRow = { name: string; row: SecretSurfaceRow; unread?: ReadonlySet<string> };

const SECRET_COLUMNS: DataTableColumn<SecretListRow>[] = [
  {
    key: "name",
    header: "Name",
    // Mono: a secret name is an identifier.
    className: "font-mono",
    render: (_, { row }) => row.name,
  },
  {
    key: "status",
    header: "Status",
    render: (_, { row, unread }) => (
      <Status
        size="sm"
        tone={rowStatusVariant(row)}
        label={<span className="text-xs">{statusLabel(row, unread)}</span>}
      />
    ),
  },
  {
    key: "version",
    header: "Version",
    className: "font-mono text-xs text-ink-muted",
    render: (_, { row }) =>
      row.summary && row.summary.currentVersion > 0 ? `v${row.summary.currentVersion}` : "—",
  },
  {
    key: "updated",
    header: "Last updated",
    className: "text-xs text-ink-muted",
    render: (_, { row }) => (row.summary?.updatedAt ? <Ago at={row.summary.updatedAt} /> : "—"),
  },
  {
    key: "declaredBy",
    header: "Declared by",
    className: "text-xs text-ink-muted",
    render: (_, { row }) => <DeclaredBy row={row} />,
  },
];

/**
 * The table: forge-ui's DataTable, stacked into cards on a phone. The whole
 * row opens the secret, not a trailing "View" link — the row IS the
 * affordance. No values are shown or fetched.
 */
function SecretList({
  rows,
  onSelect,
  unread,
}: {
  rows: SecretSurfaceRow[];
  onSelect: (name: string) => void;
  unread?: ReadonlySet<string>;
}) {
  return (
    <DataTable<SecretListRow>
      stacked
      ariaLabel="Secrets in this environment"
      columns={SECRET_COLUMNS}
      data={rows.map((row) => ({ name: row.name, row, unread }))}
      getRowKey={(r) => r.name}
      getRowAction={(r) => () => onSelect(r.name)}
      getRowProps={(r) => ({ "data-testid": `secret-row-${r.name}` })}
    />
  );
}

/**
 * Which workloads declare this secret. Names are identifiers, so mono.
 *
 * An orphan says so in prose rather than showing an empty cell: "nothing
 * injects this" is a finding, and a blank cell reads as missing data.
 */
function DeclaredBy({ row }: { row: SecretSurfaceRow }) {
  if (row.origin === "orphan") {
    return <span className="italic">Nothing declares this</span>;
  }
  const names = row.declaredBy.map((d) => d.workload).filter((w): w is string => !!w);
  if (names.length === 0) return <span>—</span>;
  return (
    <span className="font-mono">
      {names.slice(0, 2).join(", ")}
      {names.length > 2 && ` +${names.length - 2}`}
    </span>
  );
}

// ── Detail ──────────────────────────────────────────────────────────────────

/**
 * One secret: what it is, who wants it, and everything that has happened to it.
 *
 * The state explanation is rendered as a sentence rather than a tooltip because
 * "destroyed" and "no versions" are states a reader has genuinely not seen
 * before, and hiding the difference behind a hover is how the previous version
 * of this surface needed a legend.
 */
function SecretDetail({
  row,
  env,
  mode,
  availability,
  versions,
  versionsLoading,
  onBack,
  onSet,
  onDelete,
  onUndelete,
  onDestroy,
  pendingVersion,
  ...props
}: ManagedSecretsViewProps & { row: SecretSurfaceRow; onBack: () => void }) {
  // A value the declaration places outside the managed store is not this
  // store's to write: the surface may be writable, this row is not.
  const elsewhere = row.origin === "declared-elsewhere";
  // A row whose own store could not be read (`unread`) offers no write: its value is not known.
  const ownStoreUnread = !!props.unread?.has(row.name) && row.origin === "declared-unread";
  const canWrite = canWriteHere(mode, availability) && !elsewhere && !ownStoreUnread;
  const lock = useObsReadOnly();

  return (
    <div className="space-y-5" data-testid="secret-detail">
      <button
        type="button"
        onClick={onBack}
        className="inline-flex items-center gap-1.5 text-xs text-ink-muted transition-colors hover:text-ink"
      >
        <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
        All secrets
      </button>

      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-2">
          {/* The secret name is the page's subject AND an identifier: mono. */}
          <h2 className="font-mono text-base font-semibold text-ink">{row.name}</h2>
          <div className="flex items-center gap-2.5">
            <Status
              size="sm"
              tone={rowStatusVariant(row)}
              label={<span className="text-xs">{statusLabel(row, props.unread)}</span>}
            />
            <span className="font-mono text-xs text-ink-muted">{env}</span>
          </div>
          <p className="max-w-2xl text-xs leading-relaxed text-ink-muted" data-testid="secret-detail-explanation">
            {elsewhere ? (
              <WithCode text={outsideStoreExplanation(row.name, env, row.provider)} />
            ) : ownStoreUnread
              ? "A workload declares this secret, but its app's store couldn't be read from here, so whether it holds a value is not known. This is not a statement that it is missing."
            : row.origin === "declared-unset"
              ? "A workload in this environment declares this secret and the store has never held a value for it. Deploys that need it will fail until it is set."
              : row.origin === "declared-unread"
                ? "A workload in this environment declares this secret, but its store could not be read from here, so whether it holds a value is not known. This is not a statement that it is missing."
                : row.origin === "declared-present"
                  ? "Forge reports the store holds a value for this secret. Its version history lives in the store, which Reliant cannot read for this environment."
                  : row.state
                ? managedSecretStateExplanation(row.state)
                : ""}
          </p>
        </div>

        {canWrite && (
          <button
            type="button"
            onClick={() => onSet(row)}
            disabled={lock.readOnly}
            title={lock.readOnly ? lock.reason : undefined}
            data-testid="set-new-version"
            className={cn(
              "inline-flex shrink-0 items-center gap-1.5 rounded-md px-3 py-1.5 text-sm font-medium",
              "bg-primary text-primary-foreground transition-colors hover:bg-primary/90 disabled:cursor-not-allowed disabled:opacity-50"
            )}
          >
            {row.origin === "declared-unset" ? "Set value" : "Set new version"}
          </button>
        )}
      </div>

      {row.declaredBy.length > 0 && (
        <section className="space-y-2">
          <h3 className="text-2xs font-medium text-ink-muted">
            Declared by
          </h3>
          <ul className="space-y-1">
            {row.declaredBy.map((decl, i) => (
              <li key={`${decl.workload}-${i}`} className="text-xs text-ink-muted">
                <span className="font-mono text-ink">{decl.workload ?? "—"}</span>
                {decl.kind && <span> · {decl.kind}</span>}
              </li>
            ))}
          </ul>
        </section>
      )}

      {props.actionError && (
        <p
          role="alert"
          data-testid="secret-action-error"
          className="flex max-w-2xl gap-2 text-xs leading-relaxed text-danger-ink"
        >
          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>{props.actionError}</span>
        </p>
      )}

      {elsewhere ? null : availability === "not-ensured" || availability === "provider-unknown" ? (
        // Nothing has been stored for this environment yet, so there is no
        // history to be missing. Saying it "cannot be read" would describe a
        // failure where there is simply nothing there yet.
        //
        // It no longer says "setting a value here creates the first one":
        // with no row there is nowhere to set one (§10 state 3), so that was
        // an offer of a write this console cannot perform.
        <p className="max-w-2xl text-xs text-ink-muted" data-testid="version-history-not-ensured">
          No versions yet — this environment hasn&apos;t been built, so nothing has ever held a
          value for it.
        </p>
      ) : availability !== "available" || ownStoreUnread ? (
        // Only the store knows a secret's versions. When it cannot be read
        // here, "No versions yet" would be a claim — say where they are.
        <p className="max-w-2xl text-xs text-ink-muted" data-testid="version-history-unavailable">
          Version history is kept in the store, which cannot be read from here for this environment.
        </p>
      ) : (
      <section className="space-y-2">
        <h3 className="text-2xs font-medium text-ink-muted">
          Version history
        </h3>
        <SecretVersionHistory
          name={row.name}
          versions={versions}
          isLoading={versionsLoading}
          canMutate={canWrite}
          onDelete={(v) => onDelete(row.name, v)}
          onUndelete={(v) => onUndelete(row.name, v)}
          onDestroy={(v) => onDestroy(row.name, v)}
          pendingVersion={pendingVersion}
        />
      </section>
      )}
    </div>
  );
}

// ── Empty & loading ─────────────────────────────────────────────────────────

/**
 * One calm sentence plus one action — and the action only when there is one.
 *
 * The external case is the important one: it gets NO button, because forge
 * never sees those values and a create affordance there would teach a
 * falsehood. It gets the sentence that says where the value actually comes
 * from instead.
 */
function EmptyState({
  mode,
  availability,
  canWrite,
  onAdd,
}: {
  mode: SecretSurfaceMode;
  availability: ManagedStoreAvailability;
  canWrite: boolean;
  onAdd: () => void;
}) {
  const lock = useObsReadOnly();
  return (
    <div
      data-testid="secrets-empty"
      className="flex flex-col items-center gap-3 rounded-lg border border-dashed border-border px-6 py-14 text-center"
    >
      <KeyRound className="h-5 w-5 text-ink-muted" aria-hidden="true" />
      <p className="max-w-md text-sm text-ink-muted">
        {/* The two no-row availabilities say what to RUN, not "add one now"
            (#353, §10 state 3). They used to promise that a value added here
            was kept for the first deploy — which this console could only
            honour by guessing the environment's immutable kind. The write is
            gone, so the invitation is too, and what replaces it is the step
            that makes the environment writable for good. */}
        {mode === "managed"
          ? availability === "not-ensured" || availability === "provider-unknown"
            ? "This environment hasn't been built yet, so nothing holds a value for it. Run forge env build for it, or open Preview with your daemon online — after that its secrets can be set here, with your daemon offline."
            : "No secrets in this environment yet."
          : mode === "managed-remote"
            ? "No secrets are declared here, and Reliant cannot read the managed store. Set one with forge env secret set."
          : mode === "external"
            ? "No secrets are declared here. An external secret manager holds the values for this environment, so they are provisioned outside reliant."
            : mode === "file"
              ? null
              : "This environment has no secret store configured."}
        {/* The file case names the command, because "your machine holds it"
            without "and here is how you write it" is half an answer. */}
        {mode === "file" && (
          <>
            No secrets are declared here. This environment reads values from a gitignored file on
            your own machine — set one with <span className="font-mono">forge env secret set</span>.
          </>
        )}
      </p>
      {canWrite && (
        <button
          type="button"
          onClick={onAdd}
          disabled={lock.readOnly}
          title={lock.readOnly ? lock.reason : undefined}
          data-testid="add-secret-empty"
          className="mt-1 disabled:cursor-not-allowed disabled:opacity-50 inline-flex items-center gap-1.5 rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground transition-colors hover:bg-primary/90"
        >
          <Plus className="h-3.5 w-3.5" aria-hidden="true" />
          Add secret
        </button>
      )}
    </div>
  );
}

function SecretListSkeleton() {
  return (
    <div
      className="overflow-hidden rounded-lg border border-border bg-surface"
      data-testid="secrets-skeleton"
    >
      <span className="sr-only">Loading secrets…</span>
      {[0, 1, 2, 3].map((i) => (
        <div key={i} className="flex items-center gap-4 border-b border-border/60 px-4 py-3 last:border-0">
          <div className="h-3.5 w-40 animate-pulse rounded bg-ink/[0.06]" />
          <div className="h-3.5 w-16 animate-pulse rounded bg-ink/[0.06]" />
          <div className="h-3.5 w-10 animate-pulse rounded bg-ink/[0.06]" />
        </div>
      ))}
    </div>
  );
}
