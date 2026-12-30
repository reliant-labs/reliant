// Copyright (c) 2025 Reliant Labs

/**
 * "New flag": the short form that creates a flag (a change) in one environment.
 *
 * The key comes from the project's changes.yaml. The keys this page already
 * knows a release declares are offered. A key the chosen environment's
 * release is known not to declare is accepted with a note saying so: it can be
 * drafted and previewed now, and turned on once a release that declares it is
 * deployed. When what the release declares is unknown, nothing is claimed.
 *
 * A new flag is always off. Who gets it (on, a percentage, or comparing
 * versions) is decided on the flag's page, which opens next.
 */

import { useEffect, useId, useState } from "react";
import { useNavigate } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { useCreateChange } from "@/hooks/controlplane/changes-service-hooks_gen";
import { NO_REFETCH, useRememberChange } from "@/hooks/changes-queries";
import { createChangeRequest } from "@/services/controlPlane/changes/changesRequests";
import { describeChangeError } from "@/services/controlPlane/changes/errors";
import { FIELD } from "../controlStyles";

import { CHANGE_KEY } from "./changeModel";

export interface NewChangeEnv {
  id: string;
  name: string;
}

export interface NewChangeDialogProps {
  open: boolean;
  onClose: () => void;
  envs: NewChangeEnv[];
  defaultEnvId: string;
  /** Keys a release of this project is known to declare. */
  declaredKeys: string[];
  /** Whether the environment's release declares the key; null when that could not be read. */
  declares: (environmentId: string, key: string) => boolean | null;
  changeHref: (changeId: string) => string;
}

export function NewChangeDialog({ open, onClose, envs, defaultEnvId, declaredKeys, declares, changeHref }: NewChangeDialogProps) {
  const remember = useRememberChange();
  const navigate = useNavigate();
  const id = useId();
  const [envId, setEnvId] = useState(defaultEnvId);
  const [key, setKey] = useState("");
  const [description, setDescription] = useState("");

  useEffect(() => {
    if (open) setEnvId((current) => (envs.some((e) => e.id === current) ? current : defaultEnvId));
  }, [open, envs, defaultEnvId]);

  const create = useCreateChange({
    ...NO_REFETCH,
    onSuccess: ({ change }) => {
      remember(change);
      onClose();
      setKey("");
      setDescription("");
      void navigate({ href: changeHref(change?.id ?? "") });
    },
  });
  const submit = () => create.mutate(createChangeRequest({ environmentId: envId, key: key.trim(), description: description.trim(), unit: "user" }));

  const trimmed = key.trim();
  const keyValid = CHANGE_KEY.test(trimmed);
  const undeclared = keyValid && declares(envId, trimmed) === false;
  const canSubmit = keyValid && !!envId && !create.isPending;

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="New flag"
      description="A flag starts off. You decide who gets it on the next screen."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={submit} disabled={!canSubmit} loading={create.isPending} data-testid="new-change-submit">
            Create flag
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (canSubmit) submit();
        }}
      >
        <div className="space-y-1.5">
          <label htmlFor={`${id}-key`} className="block text-ui font-medium text-ink">
            Key
          </label>
          <input
            id={`${id}-key`}
            list={`${id}-keys`}
            value={key}
            onChange={(event) => setKey(event.target.value)}
            placeholder="new-checkout"
            autoComplete="off"
            spellCheck={false}
            className={`${FIELD} w-full font-mono`}
            aria-invalid={trimmed !== "" && !keyValid}
            data-testid="new-change-key"
          />
          <datalist id={`${id}-keys`}>
            {declaredKeys.map((k) => (
              <option key={k} value={k} />
            ))}
          </datalist>
          {trimmed !== "" && !keyValid ? (
            <p className="text-meta text-danger-ink">Use lowercase letters, digits, dots, dashes and underscores, starting with a letter.</p>
          ) : undeclared ? (
            <p className="text-meta text-ink-muted" data-testid="new-change-undeclared">
              Not declared yet. You can draft and preview it now; turning it on waits for a release whose changes.yaml declares <code className="font-mono">{trimmed}</code>.
            </p>
          ) : (
            <p className="text-meta text-ink-muted">The key your app reads, as changes.yaml declares it.</p>
          )}
        </div>

        <div className="space-y-1.5">
          <label htmlFor={`${id}-env`} className="block text-ui font-medium text-ink">
            Environment
          </label>
          <select id={`${id}-env`} value={envId} onChange={(event) => setEnvId(event.target.value)} className={`${FIELD} w-full`} data-testid="new-change-env">
            {envs.map((e) => (
              <option key={e.id} value={e.id}>
                {e.name}
              </option>
            ))}
          </select>
        </div>

        <div className="space-y-1.5">
          <label htmlFor={`${id}-desc`} className="block text-ui font-medium text-ink">
            Description <span className="font-normal text-ink-muted">(optional)</span>
          </label>
          <textarea
            id={`${id}-desc`}
            value={description}
            onChange={(event) => setDescription(event.target.value)}
            rows={2}
            maxLength={2000}
            placeholder="What this changes, and why"
            className={`${FIELD} h-auto w-full py-1.5`}
          />
        </div>

        {create.error && (
          <p role="alert" className="text-meta text-danger-ink">
            {describeChangeError(create.error)}
          </p>
        )}
      </form>
    </Modal>
  );
}
