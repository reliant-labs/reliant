// Copyright (c) 2025 Reliant Labs

/**
 * ONE ENVIRONMENT'S SECRETS, WITH NO DAEMON ANYWHERE.
 *
 * ── WHAT CHANGED, AND WHY IT MATTERS MORE HERE THAN ANYWHERE ────────────────
 *
 * The "declared but never set" row — a workload asks for a secret and nobody
 * has ever written one — is the row a user comes to this screen to find: it is
 * the one that stops a deploy. It used to come from `forge.secret_list` on the
 * daemon, which made the single most valuable row on the page disappear
 * whenever a laptop slept.
 *
 * It now comes from `declared_shape.secrets` on the environment's
 * control-plane row (design §10 state 1). `forge env build`, `forge env
 * deploy` and Register all record that shape, so the names are on the control
 * plane from the moment anything has touched the environment — and since the
 * managed store is also the control plane, BOTH halves of the join are one
 * round trip away with the user's session. The shape carries secret names and
 * providers only (F-13); there is no field in it that could hold a value.
 *
 * ── THE THREE STATES OF §10 ─────────────────────────────────────────────────
 *
 *   1. a row exists      answered entirely from the row: its kind, and
 *                        declared_shape.secrets[].provider. Needs no daemon,
 *                        and this is the overwhelmingly common case because a
 *                        row exists as soon as anything has been built or
 *                        registered. Values are settable.
 *   2. no row, Preview   the Preview tab registers the environment from
 *                        forge's render, which produces state 1. Not this
 *                        component's job.
 *   3. no row at all     the form is DISABLED with the remedy. Note the
 *                        asymmetry and keep it: the form is disabled because
 *                        the VALUE IS UNKNOWN (an environment's kind is
 *                        immutable and nothing has stated it), not because the
 *                        daemon is offline. An environment that has been built
 *                        once never returns to state 3, however often the
 *                        daemon comes and goes.
 *
 * ── THE USER IS NEVER ASKED HOW THE ENVIRONMENT RUNS (#353) ─────────────────
 *
 * In NO state does this surface ask. State 1 reads the kind off the row,
 * state 2 is Register's job, and state 3 says what to RUN instead of offering
 * a radio group — because an environment's kind is immutable once recorded, so
 * a human answering it under a secret form writes a guess that can never be
 * corrected. That is the question #353 then had to catch server-side with a
 * FailedPrecondition, and it is deleted rather than kept as a fallback.
 *
 * Nothing here holds a value. The value lives inside SetSecretModal's form
 * state for one submit and is cleared on close; there is no reveal, because no
 * RPC this app calls could serve one.
 */

import { useCallback, useEffect, useMemo, useState } from "react";

import Modal from "@/components/forge-ui/modal";
import { isMergedEnvId } from "@/hooks/appSet";
import {
  UNOWNED_SECRET,
  type SecretTarget,
  useDeleteManagedSecret,
  useDestroyManagedSecret,
  useEnvironmentShape,
  useInvalidateManagedSecrets,
  useManagedSecretVersions,
  useManagedSecrets,
  useSetManagedSecret,
  useUndeleteManagedSecret,
} from "@/hooks/forge-queries";
import type { LiveEnv } from "@/services/forge/live";
import type { ForgeSecretsReport } from "@/services/forge/secrets";
import { normalizeEndpoint, type ManagedStoreTarget } from "@/services/forge/secretStore";
import { CONTROL_PLANE_API_URL } from "@/services/controlPlane/config";
import type { SecretSurfaceRow } from "@/services/forge/secretSurface";

import { ManagedSecretsView } from "../Secrets/ManagedSecretsView";
import { SetSecretModal } from "../Secrets/SetSecretModal";
import { StepUpDialog, StepUpPanel } from "../Secrets/StepUpDialog";
import { isStepUpCancelled, useStepUpGate } from "../Secrets/useStepUpGate";
import { useObsReadOnly } from "../Observability/obsReadOnly";

/**
 * §10 STATE 3's remedy, in the exact words the design settles on.
 *
 * One function, used by the panel AND by the disabled form inside it, because
 * two copies of a sentence this specific drift the first time one is edited —
 * and the two would then disagree on the same screen about what to run.
 *
 * It names a command and a tab, not a cause. "The daemon is offline" is not
 * the reason the form is inert: an environment that has been built once stays
 * writable with the daemon down forever. The reason is that nothing has yet
 * stated how this environment runs.
 */
export function notBuiltRemedy(env: string): string {
  return `${env} hasn't been built yet. Run \`forge env build ${env}\`, or open Preview with your daemon online.`;
}

export interface LiveSecretsSectionProps {
  projectId: string | null;
  /** Null means state 3: no control-plane row for this environment. */
  env: LiveEnv | null;
  /** The environment name from the route — needed for state 3's copy. */
  envName?: string;
  forgeProject: string | null;
  selectedSecret: string | null;
  /**
   * Over a set of apps (hooks/appSet.tsx), the member environment id the
   * selected secret belongs to; `selectedSecret` is then the name that
   * environment's store knows it by. Absent: `selectedSecret` is a name as
   * this page shows it (one app, or a link written before owners were).
   */
  selectedSecretOwner?: string | null;
  /** Select a secret: over a set, by its owner and bare name, so the detail stays bound to it. */
  onSelectSecret: (name: string | null, owner?: string | null) => void;
}

/** The set-secret form's subject: the secret updated (null: a new one), and over a set the owner captured when it opened. */
interface ModalState {
  existing: { name: string; currentVersion: number; storeName?: string } | null;
  target: SecretTarget | null;
}

export function LiveSecretsSection({
  projectId,
  env,
  envName,
  selectedSecret,
  selectedSecretOwner = null,
  onSelectSecret,
}: LiveSecretsSectionProps) {
  const name = env?.name ?? envName ?? "";
  const lock = useObsReadOnly();

  // The store is keyed on the environment's control-plane id, which the row
  // supplies directly. No forge report, no endpoint comparison, no guessed id:
  // the id was issued by THIS console's control plane because the row came
  // from it.
  const target: ManagedStoreTarget = useMemo(() => {
    if (!CONTROL_PLANE_API_URL) return { kind: "none", availability: "no-control-plane" };
    if (!env) {
      // State 3. `provider-unknown` is the honest availability: nothing has
      // stated where this environment's secrets live, which is a different
      // claim from "they are not in the managed store".
      return { kind: "none", availability: "provider-unknown" };
    }
    return {
      kind: "lookup",
      environmentId: env.id,
      endpoint: normalizeEndpoint(CONTROL_PLANE_API_URL),
    };
  }, [env]);

  const environmentId = target.kind === "lookup" ? target.environmentId : null;
  // A set's environment (hooks/appSet.tsx): every member's of this name, each secret one member env's.
  const merged = !!environmentId && isMergedEnvId(environmentId);

  const managed = useManagedSecrets(name, target);
  const owners = managed.data?.owners;
  const stores = managed.data?.stores;

  /**
   * The secret open in detail, over a set: its shown name and its owner.
   *
   * The owner is the URL's (`selectedSecretOwner` + bare name) and is never
   * re-derived: a refresh that moves the name to another member does not move
   * the detail, or any write from it. A link that names only a shown name
   * opens the detail only when the name says its app (`app/NAME`), and is then
   * pinned to that owner (below); a bare name several members could mean is
   * not opened at all — never one of them picked silently.
   */
  const selection = useMemo((): { shown: string | null; target: SecretTarget | null } => {
    if (!merged || !selectedSecret) return { shown: selectedSecret, target: null };
    if (selectedSecretOwner) {
      if (!stores?.some((store) => store.environmentId === selectedSecretOwner)) return { shown: null, target: null };
      const shown = [...(owners ?? [])].find(([, owner]) => owner.environmentId === selectedSecretOwner && owner.name === selectedSecret)?.[0] ?? null;
      return { shown, target: { environmentId: selectedSecretOwner, name: selectedSecret } };
    }
    // A link by shown name names its owner only when qualified (`app/NAME`). A
    // bare name is read as no one's: whether another member also holds it is
    // not known until every member's environment has been read, so resolving
    // it would pick whichever member answered first.
    const at = selectedSecret.indexOf("/");
    const store = at > 0 ? stores?.find((candidate) => candidate.app === selectedSecret.slice(0, at)) : undefined;
    if (!store) return { shown: null, target: null };
    const target = { environmentId: store.environmentId, name: selectedSecret.slice(at + 1) };
    const shown = [...(owners ?? [])].find(([, owner]) => owner.environmentId === target.environmentId && owner.name === target.name)?.[0] ?? null;
    return { shown, target };
  }, [merged, selectedSecret, selectedSecretOwner, owners, stores]);

  useEffect(() => {
    if (merged && selectedSecret && !selectedSecretOwner && selection.target) onSelectSecret(selection.target.name, selection.target.environmentId);
  }, [merged, selectedSecret, selectedSecretOwner, selection.target, onSelectSecret]);

  const selectSecret = useCallback(
    (shown: string | null) => {
      const owner = merged && shown ? owners?.get(shown) : undefined;
      if (owner) onSelectSecret(owner.name, owner.environmentId);
      else onSelectSecret(shown, null);
    },
    [merged, owners, onSelectSecret]
  );

  const versions = useManagedSecretVersions(projectId, name, environmentId, selectedSecret, selection.target);

  const setMutation = useSetManagedSecret(environmentId);
  const deleteMutation = useDeleteManagedSecret(environmentId);
  const undeleteMutation = useUndeleteManagedSecret(environmentId);
  const destroyMutation = useDestroyManagedSecret(environmentId);

  const [modal, setModal] = useState<ModalState | null>(null);
  /** Over a set, "Confirm now" first asks which member's environment it is for. */
  const [unlockPick, setUnlockPick] = useState(false);
  /** Why the last row action failed; cleared by the next one. */
  const [actionError, setActionError] = useState<string | null>(null);

  // A protected environment (design D6) refuses a change without a live
  // step-up. Every write below goes through the gate, which opens the code
  // dialog on that refusal and retries the write once the user confirms. A
  // confirmed step-up also refreshes the listing, whose grant drives the
  // header's countdown.
  const invalidate = useInvalidateManagedSecrets(environmentId);
  const gate = useStepUpGate(environmentId, { onGranted: invalidate });

  /**
   * The declared names, in the shape ManagedSecretsView's join already reads.
   *
   * Adapting the control plane's declared shape into forge's report type
   * rather than reimplementing the join: the join IS the screen's most
   * valuable logic (declared-unset versus orphan versus declared-unread, in
   * services/forge/secretSurface.ts), it is already tested, and a second
   * implementation reading a different source would be free to disagree with
   * it about which row is a blocker.
   *
   * `provider` comes from the shape's own secrets. forge's providers and the
   * shape's are the same vocabulary, so `hosted` means the managed store here
   * exactly as it does in forge's report.
   *
   * The shape is fetched for this one environment (GetEnvironmentShape); the
   * Live roster carries only whether it exists.
   */
  const shapeQuery = useEnvironmentShape(env?.declared ? env.id : null);
  const shape = shapeQuery.data;
  const declared: ForgeSecretsReport | null = useMemo(() => {
    if (!shape) return null;
    return {
      env: env?.name,
      provider: shape.secrets[0]?.provider || "hosted",
      // Presence is NOT claimed from the shape. A declaration says a workload
      // asks for the secret; it says nothing about whether a value exists, and
      // the managed store is the only thing that can answer that. Leaving
      // `verifiable` unset keeps the join reading the store rather than
      // inventing a presence.
      // Each secret keeps its OWN provider. An `external` one (a
      // forge.ExternalSecret such as cert-manager's `cloudflare-api-token`)
      // is a Kubernetes Secret provisioned in the cluster: the join shows it
      // as provided there rather than "Not set" with a write the store
      // refuses, whatever the env's other secrets use.
      secrets: shape.secrets.map((secret) => ({
        name: secret.name,
        provider: secret.provider || undefined,
        declared_by: secret.declaredBy.map((workload) => ({ workload })),
      })),
    };
  }, [shape, env?.name]);

  const availability =
    managed.data?.availability ?? (target.kind === "none" ? target.availability : "unreachable");
  const storeAvailable = availability === "available";

  const closeModal = useCallback(() => {
    // Closing the form while it waits on a code abandons the change: the
    // held write is rejected and nothing is saved.
    gate.cancel();
    setModal(null);
    setMutation.reset();
  }, [setMutation, gate]);

  /** A set's member env of `app` in this environment, as a write's target for `bare`. */
  const memberTarget = useCallback(
    (app: string | undefined, bare: string): SecretTarget | null => {
      const store = app ? stores?.find((candidate) => candidate.app === app) : undefined;
      return store ? { environmentId: store.environmentId, name: bare } : null;
    },
    [stores]
  );

  const handleSubmit = useCallback(
    async ({ app, ...args }: { name: string; value: string; cas?: number; app?: string }) => {
      // Over a set the write goes to the owner captured when the form opened
      // (an update) or to the picked app's environment (a new secret), never
      // to whoever owns the name now; with neither, the write is refused.
      const owner = merged ? (modal?.existing ? modal.target : memberTarget(app, args.name)) : null;
      const write = () => setMutation.mutateAsync(owner ? { ...args, target: owner } : args);
      await gate.run(write, owner?.environmentId).then(
        () => {
          setModal(null);
          setMutation.reset();
        },
        // Swallowed: the modal renders the mutation's error itself, and an
        // unhandled rejection here would surface the value-carrying request
        // in a console trace.
        () => undefined
      );
    },
    [setMutation, gate, merged, modal, memberTarget]
  );

  /**
   * A row action (delete / undelete / destroy) through the gate. A failure
   * other than the user closing the code dialog gets a sentence on the
   * detail view — these used to fail silently.
   */
  const runAction = useCallback(
    (label: string, action: () => Promise<unknown>, on?: string) => {
      setActionError(null);
      gate.run(action, on).catch((err: unknown) => {
        if (isStepUpCancelled(err)) return;
        setActionError(`${label} failed: ${err instanceof Error ? err.message : "unknown error"}`);
      });
    },
    [gate]
  );

  /**
   * A version action on the secret open in detail. Over a set it goes to the
   * detail's owner (`selection`), captured from the URL; a name that is not
   * the detail's has no owner here, and is refused rather than guessed.
   */
  const versionAction = useCallback(
    (label: string, secret: string, mutate: (target: SecretTarget | undefined) => Promise<unknown>) => {
      if (!merged) return runAction(label, () => mutate(undefined));
      const owner = secret === selection.shown ? selection.target : null;
      if (!owner) {
        setActionError(`${label} failed: ${UNOWNED_SECRET}`);
        return;
      }
      runAction(label, () => mutate(owner), owner.environmentId);
    },
    [merged, runAction, selection]
  );

  /** Over a set, the member stores a step-up can be for: the protected ones that answered. */
  const protectedStores = useMemo(() => (stores ?? []).filter((store) => store.readable && store.protected), [stores]);
  const unlock = useCallback(() => {
    if (!merged) return gate.unlock();
    if (protectedStores.length === 1) return gate.unlock(protectedStores[0]!.environmentId);
    setUnlockPick(true);
  }, [merged, gate, protectedStores]);
  /** The environment a step-up is for, as the dialog names it: over a set, `app/env`. */
  const stepUpEnv = useMemo(() => {
    const app = merged ? stores?.find((store) => store.environmentId === gate.environmentId)?.app : undefined;
    return app ? `${app}/${name}` : name;
  }, [merged, stores, gate.environmentId, name]);

  const pendingVersion =
    (deleteMutation.isPending && deleteMutation.variables?.versions?.[0]) ||
    (undeleteMutation.isPending && undeleteMutation.variables?.versions?.[0]) ||
    (destroyMutation.isPending && destroyMutation.variables?.versions?.[0]) ||
    null;

  // ── STATE 3: no row. The form is offered and DISABLED, with the remedy. ──
  //
  // Offered rather than withheld, because the remedy is the thing the user
  // came here for: someone looking for "where do I put my secret" learns more
  // from a form that says what to run than from a screen with no form on it.
  // Disabled rather than asking, because the DESTINATION is unknown — an
  // environment's kind is immutable once recorded, and a human answering that
  // under a secret form is exactly the guess #353 had to catch afterwards
  // with a FailedPrecondition.
  //
  // The remedy also sits outside the modal, so it is readable without
  // clicking anything. One constant, so the two cannot drift.
  if (!env) {
    return (
      <div className="space-y-3" data-testid="live-secrets-not-built">
        <p className="rounded-lg border border-dashed border-border px-4 py-3 text-sm text-ink-muted">
          <span className="font-mono text-ink">{name}</span> hasn&apos;t been built yet. Run{" "}
          <code className="font-mono text-ink">forge env build {name}</code>, or open Preview
          with your daemon online.
        </p>

        <button
          type="button"
          onClick={() => setModal({ existing: null, target: null })}
          disabled={lock.readOnly}
          title={lock.readOnly ? lock.reason : undefined}
          data-testid="add-secret"
          className="disabled:cursor-not-allowed disabled:opacity-50 rounded-md border border-border px-3 py-1.5 text-sm text-ink-muted transition-colors hover:text-ink"
        >
          Add secret
        </button>

        <SetSecretModal
          open={modal !== null}
          onClose={closeModal}
          env={name}
          existing={null}
          takenNames={[]}
          onSubmit={handleSubmit}
          isSubmitting={false}
          error={null}
          disabledReason={notBuiltRemedy(name)}
        />
      </div>
    );
  }

  return (
    <div className="space-y-3" data-testid="live-secrets">
      {env.kind === "local" && (
        <p data-testid="secrets-local-pull" className="text-xs text-ink-muted">
          <code className="font-mono text-ink">forge env up</code> pulls these into the
          processes it starts, in memory — they are never written to disk.
        </p>
      )}

      <ManagedSecretsView
        env={env.name}
        // A control-plane env row IS the managed store's provider: the row's
        // existence is what makes the store addressable, so the surface is
        // `managed` when the store answered and read-only when it did not.
        mode={storeAvailable ? "managed" : "managed-remote"}
        availability={availability}
        report={declared}
        managed={managed.data?.secrets ?? []}
        isLoading={(managed.isLoading && !managed.data) || shapeQuery.isLoading}
        selectedName={selection.shown}
        onSelect={selectSecret}
        unread={managed.data?.unread}
        versions={versions.data?.versions ?? []}
        versionsLoading={versions.isLoading}
        onAdd={() => setModal({ existing: null, target: null })}
        onSet={(row: SecretSurfaceRow) => {
          // Over a set, the row's owner as of this click: the form writes to it and only it.
          const owner = merged ? (owners?.get(row.name) ?? null) : null;
          setModal({
            existing: { name: row.name, currentVersion: row.summary?.currentVersion ?? 0, ...(owner ? { storeName: owner.name } : {}) },
            target: owner && { environmentId: owner.environmentId, name: owner.name },
          });
        }}
        onDelete={(secret, version) =>
          versionAction(`Deleting version ${version}`, secret, (owner) =>
            deleteMutation.mutateAsync({ name: secret, versions: [version], target: owner })
          )
        }
        onUndelete={(secret, version) =>
          versionAction(`Restoring version ${version}`, secret, (owner) =>
            undeleteMutation.mutateAsync({ name: secret, versions: [version], target: owner })
          )
        }
        onDestroy={(secret, version) =>
          versionAction(`Destroying version ${version}`, secret, (owner) =>
            destroyMutation.mutateAsync({ name: secret, versions: [version], target: owner })
          )
        }
        pendingVersion={typeof pendingVersion === "number" ? pendingVersion : null}
        envKind={env.kind}
        protection={
          managed.data
            ? {
                protected: managed.data.protected,
                stepUpValidUntil: managed.data.stepUpValidUntil,
                localGrantUntil: gate.grantUntil,
              }
            : undefined
        }
        onUnlock={unlock}
        actionError={actionError}
      />

      {/* Row actions and "Confirm now" confirm in their own dialog; the
          set-secret form hosts the same panel inside itself instead, so two
          modals never stack. */}
      <StepUpDialog gate={gate} env={stepUpEnv} open={gate.isOpen && modal === null} />

      {/* Over a set, "Confirm now" is for one member's environment: which. */}
      <Modal open={unlockPick} onClose={() => setUnlockPick(false)} size="sm" title="Confirm changes for which app?">
        <div className="space-y-3" data-testid="step-up-app-pick">
          <p className="text-sm text-ink-muted">
            Each app&apos;s <span className="font-mono text-ink">{env.name}</span> is protected on its own. Choose the one to confirm for.
          </p>
          <div className="flex flex-wrap gap-2">
            {protectedStores.map((store) => (
              <button
                key={store.environmentId}
                type="button"
                data-testid={`step-up-app-${store.app}`}
                onClick={() => {
                  setUnlockPick(false);
                  gate.unlock(store.environmentId);
                }}
                className="rounded-md border border-border px-3 py-1.5 font-mono text-sm text-ink transition-colors hover:bg-surface-sunken"
              >
                {store.app}
              </button>
            ))}
          </div>
        </div>
      </Modal>

      <SetSecretModal
        open={modal !== null}
        onClose={closeModal}
        env={env.name}
        existing={modal?.existing ?? null}
        // Over a set, as `app/NAME` for every member's name: the form checks a new name against the picked app's.
        takenNames={
          merged
            ? [...(owners?.values() ?? [])].map((owner) => `${owner.app}/${owner.name}`)
            : (managed.data?.secrets ?? []).map((secret) => secret.name)
        }
        onSubmit={handleSubmit}
        isSubmitting={setMutation.isPending}
        error={(setMutation.error as Error | null) ?? null}
        isProtected={managed.data?.protected === true}
        stepUp={gate.isOpen ? <StepUpPanel gate={gate} env={stepUpEnv} /> : null}
        // No disabledReason: a row exists, so its kind is already recorded
        // and the write has a destination. §10 state 1, the common case.
      />
    </div>
  );
}
