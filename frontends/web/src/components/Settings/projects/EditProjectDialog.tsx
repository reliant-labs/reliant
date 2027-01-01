// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Projects' pencil: a project's name, and who sees it. Choosing the
 * org shows what its members will and will not see (ShareProjectDialog's
 * words) before Save shares it.
 */

import { useId, useState, type FormEvent, type ReactNode } from "react";
import { Lock, Users } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { useSetProjectShared } from "@/hooks/sharing-queries";
import { logger } from "@/lib/logger";
import { toast } from "@/lib/toast-manager";
import type { Project } from "@/store/projectStore";

import { DisclosureList } from "../../Sharing/ShareChatDialog";
import { shareErrorMessage } from "../../Sharing/shareErrors";
import { SHARED_PROJECT_DOES_NOT_SEE, SHARED_PROJECT_SEES } from "../../Sharing/ShareProjectDialog";
import { canShareProject } from "../../Sharing/shareTargets";

interface EditProjectDialogProps {
  project: Project;
  orgName: string;
  onRename: (name: string) => Promise<void>;
  onClose: () => void;
}

export function EditProjectDialog({ project, orgName, onRename, onClose }: EditProjectDialogProps) {
  const ids = { form: useId(), name: useId(), who: useId() };
  const wasShared = project.visibility === "org";
  const [name, setName] = useState(project.name);
  const [shared, setShared] = useState(wasShared);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const sharing = useSetProjectShared();
  const shareable = canShareProject(project);
  const sharingChanged = shareable && shared !== wasShared;
  const trimmed = name.trim();

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!trimmed || saving) return;
    setError("");
    setSaving(true);
    let step = "Could not rename the project";
    try {
      if (trimmed !== project.name) await onRename(trimmed);
      if (sharingChanged) {
        step = "Could not change who can read this project";
        if (shared) {
          await sharing.share(project.id);
          toast.success(`Shared with ${orgName}`);
        } else {
          await sharing.unshare(project.id);
          toast.success("Stopped sharing");
        }
      }
      onClose();
    } catch (err) {
      logger.error("[EditProjectDialog] Failed to save project", err);
      setError(shareErrorMessage(err, step));
    } finally {
      setSaving(false);
    }
  };

  const option = (value: boolean, title: string, description: string, icon: ReactNode) => (
    <label className="flex cursor-pointer items-start gap-3 px-3 py-2.5 [&+&]:border-t [&+&]:border-border-subtle">
      <input type="radio" name={ids.who} className="mt-1 size-4 accent-primary" checked={shared === value} onChange={() => setShared(value)} />
      <span className="flex min-w-0 flex-col">
        <span className="flex items-center gap-1.5 text-ui font-medium text-foreground">
          {icon}
          {title}
        </span>
        <span className="text-meta text-muted-foreground">{description}</span>
      </span>
    </label>
  );

  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      title={`Edit ${project.name}`}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={onClose} disabled={saving}>
            Cancel
          </Button>
          <Button type="submit" form={ids.form} variant="primary" disabled={!trimmed || saving} data-testid="edit-project-save">
            {saving ? "Saving…" : !sharingChanged ? "Save" : shared ? `Save and share with ${orgName}` : "Save and stop sharing"}
          </Button>
        </div>
      }
    >
      <form id={ids.form} onSubmit={(event) => void save(event)} className="space-y-4 px-6 py-4 text-ui">
        <div className="space-y-1.5">
          <label htmlFor={ids.name} className="font-medium text-foreground">
            Name
          </label>
          <input
            id={ids.name}
            autoFocus
            value={name}
            onChange={(event) => setName(event.target.value)}
            data-testid="edit-project-name"
            className="h-9 w-full rounded-md border border-input bg-background px-2.5 text-sm text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
        </div>

        {shareable ? (
          <fieldset className="space-y-2">
            <legend className="mb-2 font-medium text-foreground">Who sees it</legend>
            <div className="overflow-hidden rounded-lg border border-border">
              {option(false, "Only me", "Nobody else in your organization sees this project.", <Lock className="size-3.5" aria-hidden="true" />)}
              {option(true, `Everyone in ${orgName}`, "Every member sees it, read-only. Anyone who leaves loses access.", <Users className="size-3.5" aria-hidden="true" />)}
            </div>
          </fieldset>
        ) : null}

        {sharingChanged && shared && (
          <div className="grid gap-4 sm:grid-cols-2">
            <DisclosureList title="Members can see" items={SHARED_PROJECT_SEES} kind="sees" />
            <DisclosureList title="Members cannot see" items={SHARED_PROJECT_DOES_NOT_SEE} kind="hidden" />
          </div>
        )}
        {sharingChanged && !shared && (
          <p className="text-meta text-muted-foreground">
            Members of {orgName} will no longer see this project or its team memory. Chats in it you shared stay shared until you
            stop sharing them.
          </p>
        )}
        {error && (
          <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-meta text-destructive-ink">
            {error}
          </p>
        )}
      </form>
    </Modal>
  );
}
