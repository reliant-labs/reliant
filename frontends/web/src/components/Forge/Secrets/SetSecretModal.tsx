// Copyright (c) 2025 Reliant Labs

/**
 * The create/set flow. "secrets i have no way to create them?" — this is that.
 *
 * ── MAKING WRITE-ONLY LEGIBLE RATHER THAN MYSTERIOUS ────────────────────────
 *
 * The value field submits and never renders back. That is not a limitation this
 * form is apologising for; it is the product's central property, and a user who
 * does not understand it will come back tomorrow looking for a reveal button,
 * conclude the feature is broken, and store the value somewhere worse.
 *
 * So the form says so ONCE, plainly, next to the field it applies to — not in a
 * legend at the top of the page, which is the pattern the user rejected
 * outright. And it says WHY in terms of a fact rather than a policy: the store
 * refuses reads to this service, so there is no reveal to build. A user told
 * "we chose not to show you this" reasonably asks for the setting that turns it
 * on. A user told "the credential we hold cannot read it" understands there is
 * no such setting.
 *
 * ── autoComplete="off" AND type="password" ─────────────────────────────────
 *
 * Both, for different reasons. `type="password"` keeps the value off the screen
 * while typing, which matters on a shared screen. `autoComplete="new-password"`
 * stops the browser offering to SAVE it into a password manager keyed to
 * reliant's origin — a secret that belongs in the managed store would otherwise
 * be silently copied into a second store nobody audits.
 *
 * ── CAS: HOW CREATE DIFFERS FROM UPDATE ─────────────────────────────────────
 *
 * KV-v2's check-and-set is the mechanism, and it is passed explicitly rather
 * than letting the write be unconditional:
 *
 *   creating   cas = 0   "must not exist yet". A create that races another
 *                        create fails loudly instead of one silently
 *                        clobbering the other.
 *   updating   cas = the version the user was looking at. The write lands only
 *                        if nobody has written since this panel loaded — which
 *                        is exactly the stale-tab case.
 *
 * The failure is surfaced as its own sentence rather than a raw error, because
 * "someone else changed this while you had the form open" is a thing a person
 * can act on and `cas` is not.
 *
 * ── THE USER IS NEVER ASKED HOW THE ENVIRONMENT RUNS (#353, design §10) ─────
 *
 * This form used to ask, with a radio group, when nothing had stated the
 * environment's kind. It no longer does, and the question is not kept as a
 * fallback.
 *
 * The kind is IMMUTABLE once the environment's row exists, so a human
 * answering it under a secret form is a guess written into a field that can
 * never be corrected — which is exactly what the control plane then had to
 * guard against afterwards with a FailedPrecondition. The three states leave
 * no room for the question:
 *
 *   1. the row exists    the kind is already recorded. Nothing to ask, and
 *                        nothing to ask it OF — this state reads the row and
 *                        makes no daemon call at all, which is what keeps the
 *                        form usable with the daemon offline.
 *   2. no row, Preview   forge's render states the kind, and Preview's
 *                        Register records it. Not this form's job.
 *   3. no row, no render the kind is genuinely UNKNOWN, so the form is
 *                        DISABLED with the remedy — see `disabledReason`.
 *
 * State 3 is disabled because the VALUE IS UNKNOWN, not because the daemon is
 * offline. That asymmetry is deliberate: an environment built once never
 * returns to state 3, however often the daemon comes and goes.
 */

import { useEffect, useId, useRef, useState } from "react";
import { AlertTriangle, EyeOff, Lock } from "lucide-react";
import { ConnectError, Code } from "@connectrpc/connect";

import Modal from "@/components/forge-ui/modal";
import { useAppSet } from "@/hooks/appSet";
import { cn } from "@/lib/utils";
import { isStepUpRequired } from "@/services/forge/secretStore";

import { isStepUpCancelled } from "./useStepUpGate";
import { AppPickerField } from "../Console/consoleAppSet";

export interface SetSecretModalProps {
  open: boolean;
  onClose: () => void;
  /** The environment being written to. Shown because writing to the wrong env is easy and costly. */
  env: string;
  /**
   * The secret being updated, or null to create a new one. Drives cas: a name
   * means "update, from this version"; null means "create, must not exist".
   * `storeName` is the name the store knows it by when that differs from the
   * one shown: over a set of apps a name two members share is shown
   * `app/NAME` (hooks/appSet.tsx), and the store's own rule applies to NAME.
   */
  existing: { name: string; currentVersion: number; storeName?: string } | null;
  /** Names already in the store, so a create can refuse a collision before the round trip. */
  takenNames: string[];
  /** `app`: over a set of apps, the member a NEW secret is created in (the form's picker); `name` is then its bare name. */
  onSubmit: (args: { name: string; value: string; cas?: number; app?: string }) => Promise<unknown>;
  isSubmitting: boolean;
  /** The mutation's error, if the last attempt failed. */
  error: Error | null;
  /**
   * §10 STATE 3: why there is nowhere to write this value yet.
   *
   * Set to the remedy sentence when nothing — neither a control-plane row nor
   * a Preview render — has stated how this environment runs. The whole form is
   * then inert and submit is impossible, because the DESTINATION is unknown:
   * an environment's kind cannot be changed once recorded, so Reliant will not
   * guess it and will not ask.
   *
   * Absent in states 1 and 2, which is the ordinary case.
   */
  disabledReason?: string | null;
  /**
   * The step-up panel, when this environment is protected and refused the
   * save for want of one (design D6). It replaces the form's body while it is
   * shown; the form stays mounted underneath, so the value typed is the value
   * the confirmed retry saves, and Cancel still clears it.
   */
  stepUp?: React.ReactNode;
  /** The environment is protected: say so beside the save, before it is refused. */
  isProtected?: boolean;
}

/** forge's env-var naming shape. Matching it early beats a server rejection. */
const NAME_PATTERN = /^[A-Z][A-Z0-9_]*$/;

/**
 * The managed store's own rule for a key (control-plane secretstore): letters,
 * digits and underscores, not starting with a digit. Looser than NAME_PATTERN,
 * which a NEW name is held to; an existing name only has to be one the store
 * can take, or the save is refused with a regex the reader cannot act on.
 */
const STORE_NAME_PATTERN = /^[A-Za-z_][A-Za-z0-9_]*$/;

/**
 * Why `name` cannot be written to the managed store, in a sentence, or null
 * when it can. Exported for the view's tests and any caller that offers a
 * name it did not type.
 */
export function storeNameProblem(name: string): string | null {
  if (name === "" || STORE_NAME_PATTERN.test(name)) return null;
  return `“${name}” cannot be stored here: managed-store names use only letters, digits and underscores, and cannot start with a digit. A name with hyphens or dots is usually a Kubernetes Secret provisioned in the cluster, not a value this store holds.`;
}

export function SetSecretModal({
  open,
  onClose,
  env,
  existing,
  takenNames,
  onSubmit,
  isSubmitting,
  error,
  disabledReason = null,
  stepUp = null,
  isProtected = false,
}: SetSecretModalProps) {
  const nameId = useId();
  const valueId = useId();
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [touched, setTouched] = useState(false);
  const valueRef = useRef<HTMLInputElement>(null);

  const isUpdate = existing !== null;
  const disabled = disabledReason !== null && disabledReason !== "";
  // Over a set of apps (hooks/appSet.tsx) a new secret is one member's: the form asks which.
  const appSet = useAppSet();
  const [pickedApp, setPickedApp] = useState<string | null>(null);
  const app = appSet && !isUpdate ? (pickedApp ?? appSet.members[0]?.app ?? null) : null;

  // Reset on every open. A modal that reopens holding the previous attempt's
  // value would keep a secret in component state indefinitely, and would also
  // pre-fill the wrong secret's value when the user opens a different row.
  useEffect(() => {
    if (!open) return;
    setName(existing?.name ?? "");
    setValue("");
    setTouched(false);
    // On an update the name is fixed, so the value is the only thing to type.
    if (isUpdate) valueRef.current?.focus();
  }, [open, existing, isUpdate]);

  // Clear the value from state on close, including a cancel. Without this the
  // typed secret would sit in React state until the component unmounted.
  useEffect(() => {
    if (open) return;
    setValue("");
  }, [open]);

  const trimmedName = name.trim();
  const nameCollision =
    !isUpdate && trimmedName !== "" && (app ? takenNames.includes(`${app}/${trimmedName}`) : takenNames.includes(trimmedName));
  const nameMalformed = !isUpdate && trimmedName !== "" && !NAME_PATTERN.test(trimmedName);
  // An update's name is fixed and was offered, not typed, so it is checked
  // against the store's own rule: a name the store refuses must not reach
  // the save button.
  const unstorable = isUpdate ? storeNameProblem(existing.storeName ?? trimmedName) : null;
  const nameError = nameCollision
    ? "A secret with this name already exists in this environment. Choose another name, or set a new version on the existing one."
    : unstorable
      ? unstorable
      : nameMalformed
        ? "Use upper-case letters, digits and underscores, starting with a letter — the same shape as the environment variable it becomes."
        : null;

  const canSubmit = !disabled && trimmedName !== "" && value !== "" && !nameError && !isSubmitting;

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    setTouched(true);
    if (!canSubmit) return;
    await onSubmit({
      name: trimmedName,
      // A new secret of a set's member names the member; the caller addresses the write to its environment.
      ...(app ? { app } : {}),
      value,
      // See the header: 0 asserts "must not exist", a version asserts "nobody
      // has written since I loaded this".
      cas: isUpdate ? existing.currentVersion : 0,
    });
    // The value is cleared by the close effect. Nothing echoes it back.
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      size="md"
      title={isUpdate ? `Set a new version of ${existing.name}` : "Add a secret"}
    >
      {stepUp}
      <form
        onSubmit={handleSubmit}
        className={cn("space-y-5", stepUp && "hidden")}
        data-testid="set-secret-form"
      >
        {/*
         * §10 STATE 3. First, because it is the reason everything below it is
         * inert — a reader who meets the disabled fields first has to hunt for
         * the explanation.
         *
         * An INSET on the modal surface, in the ordinary quiet register:
         * bg-surface-sunken + border-border/60 per the elevation rules. NOT
         * destructive styling — nothing has failed, and nothing is broken. The
         * environment simply has not been built yet, which is the normal state
         * of a new environment.
         */}
        {disabled && (
          <div
            data-testid="set-secret-disabled"
            className="flex gap-2.5 rounded-md border border-border/60 bg-surface-sunken px-3 py-2.5"
          >
            <AlertTriangle
              className="mt-0.5 h-3.5 w-3.5 shrink-0 text-ink-muted"
              aria-hidden="true"
            />
            <p className="text-xs leading-relaxed text-ink-muted">{disabledReason}</p>
          </div>
        )}

        {/*
         * The environment, stated as an identifier. Writing a production value
         * into dev (or the reverse) is the expensive mistake this form can
         * cause, and the only defence is saying which one is selected.
         */}
        {app && <AppPickerField value={app} onChange={setPickedApp} />}
        <p className="text-sm text-ink-muted">
          Writing to{" "}
          <span className="font-mono text-ink">{env}</span>
          {isUpdate ? (
            <>
              {" "}
              — this creates version{" "}
              <span className="font-mono text-ink">{existing.currentVersion + 1}</span> and
              leaves the previous versions in history.
            </>
          ) : (
            "."
          )}
        </p>

        <div className="space-y-2">
          <label htmlFor={nameId} className="block text-sm font-medium text-ink">
            Name
          </label>
          <input
            id={nameId}
            value={name}
            onChange={(e) => setName(e.target.value)}
            onBlur={() => setTouched(true)}
            disabled={isUpdate || disabled}
            autoComplete="off"
            spellCheck={false}
            placeholder="DATABASE_URL"
            aria-invalid={!!nameError}
            aria-describedby={nameError ? `${nameId}-error` : undefined}
            /* Mono: this is an identifier, and it becomes an env var name. */
            className={cn(
              "w-full rounded-md border bg-surface-sunken px-3 py-2 font-mono text-sm text-ink",
              "placeholder:text-ink-subtle",
              "focus:outline-none focus:ring-2 focus:ring-ring",
              "disabled:cursor-not-allowed disabled:text-ink-muted",
              nameError ? "border-danger-border" : "border-border"
            )}
          />
          {unstorable ? (
            // Shown at once, not on blur: the field is disabled, so there is
            // no blur, and this is the reason nothing below can be saved.
            <p id={`${nameId}-error`} className="text-xs text-danger-ink" data-testid="set-secret-name-error">
              {unstorable}
            </p>
          ) : isUpdate ? (
            <p className="text-xs text-ink-muted">
              A secret&apos;s name is its identity in the store and cannot be changed.
            </p>
          ) : nameError && touched ? (
            <p id={`${nameId}-error`} className="text-xs text-danger-ink">
              {nameError}
            </p>
          ) : (
            <p className="text-xs text-ink-muted">
              This is the name a workload references, and the environment variable it becomes.
            </p>
          )}
        </div>

        <div className="space-y-2">
          <label htmlFor={valueId} className="block text-sm font-medium text-ink">
            Value
          </label>
          <input
            ref={valueRef}
            id={valueId}
            type="password"
            value={value}
            onChange={(e) => setValue(e.target.value)}
            disabled={disabled}
            /* See the header: keeps it out of the browser's password manager. */
            autoComplete="new-password"
            spellCheck={false}
            aria-describedby={`${valueId}-writeonly`}
            className={cn(
              "w-full rounded-md border border-border bg-surface-sunken px-3 py-2 font-mono text-sm text-ink",
              "focus:outline-none focus:ring-2 focus:ring-ring",
              "disabled:cursor-not-allowed disabled:text-ink-muted"
            )}
          />

          {/*
           * The write-only explanation. An INSET on the modal surface —
           * bg-surface-sunken + border-border/60 per the elevation rules, never
           * bg-surface-sunken, which inverts direction between light and dark.
           *
           * One calm paragraph attached to the field it describes, rather than
           * a banner at the top of the page.
           */}
          <div
            id={`${valueId}-writeonly`}
            data-testid="write-only-notice"
            className="flex gap-2.5 rounded-md border border-border/60 bg-surface-sunken px-3 py-2.5"
          >
            <EyeOff
              className="mt-0.5 h-3.5 w-3.5 shrink-0 text-ink-muted"
              aria-hidden="true"
            />
            <p className="text-xs leading-relaxed text-ink-muted">
              <span className="text-ink">You will not be able to read this back.</span> The
              store hands out values only to the workloads that declare them at deploy time — the
              credential reliant holds can write a version and list its history, but the store
              refuses it read access to the contents. There is no reveal to enable. Keep your own
              copy if you need one.
            </p>
          </div>
        </div>

        {isProtected && !error && (
          <p className="text-xs text-ink-muted" data-testid="set-secret-protected">
            <span className="font-mono text-ink">{env}</span> is protected: saving asks for a
            one-time code from your email unless you confirmed in the last 15 minutes.
          </p>
        )}

        {error && <SubmitError error={error} isUpdate={isUpdate} />}

        <div className="flex justify-end gap-2 border-t border-border pt-4">
          <button
            type="button"
            onClick={onClose}
            className="rounded-md px-3 py-1.5 text-sm text-ink-muted transition-colors hover:text-ink"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={!canSubmit}
            data-testid="set-secret-submit"
            className={cn(
              "rounded-md px-3 py-1.5 text-sm font-medium transition-colors",
              "bg-primary text-primary-foreground hover:bg-primary/90",
              "disabled:cursor-not-allowed disabled:opacity-50"
            )}
          >
            {isSubmitting ? "Saving…" : isUpdate ? "Save new version" : "Add secret"}
          </button>
        </div>
      </form>
    </Modal>
  );
}

/**
 * The failure sentence.
 *
 * A cas rejection gets its own wording because it is not really an error — it
 * is a concurrent edit, and the useful thing to say is what happened to the
 * user's copy of the truth, not which precondition the server evaluated.
 *
 * Note what is NOT rendered: the submitted value. `error.message` comes from
 * the transport and never carried one, and nothing here interpolates the form
 * state into a message.
 */
function SubmitError({ error, isUpdate }: { error: Error; isUpdate: boolean }) {
  // A protected environment's refusal is FailedPrecondition too, but it is
  // not a concurrent edit, and it has its own sentence. Closing the step-up
  // dialog unconfirmed lands here with nothing saved.
  if (isStepUpRequired(error) || isStepUpCancelled(error)) {
    return (
      <div
        role="status"
        data-testid="set-secret-step-up-needed"
        className="flex gap-2.5 rounded-md border border-border/60 bg-surface-sunken px-3 py-2.5"
      >
        <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0 text-ink-muted" aria-hidden="true" />
        <p className="text-xs leading-relaxed text-ink-muted">
          Nothing was saved: this environment is protected, and the change was not confirmed with a
          code. Save again to get one.
        </p>
      </div>
    );
  }
  // Aborted is the control plane's CAS conflict; AlreadyExists and
  // FailedPrecondition are what older control planes answered for it.
  const isCas =
    error instanceof ConnectError &&
    (error.code === Code.Aborted ||
      error.code === Code.AlreadyExists ||
      error.code === Code.FailedPrecondition);

  return (
    <div
      role="alert"
      data-testid="set-secret-error"
      className="flex gap-2.5 rounded-md border border-danger-border bg-danger-surface px-3 py-2.5"
    >
      <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-danger-ink" aria-hidden="true" />
      <p className="text-xs leading-relaxed text-danger-ink">
        {isCas
          ? isUpdate
            ? "Someone else wrote a new version of this secret while this form was open, so nothing was saved. Close this, re-read the current version, and try again."
            : "A secret with this name was created while this form was open, so nothing was saved. Set a new version on it instead."
          : `The secret could not be saved: ${error.message}`}
      </p>
    </div>
  );
}
