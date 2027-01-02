// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Projects' pencil: a project's name, and who can open it, with the
 * Share button that changes that (ShareDialog).
 */

import { useId, useState, type FormEvent } from "react";
import { Lock, Users } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { logger } from "@/lib/logger";
import type { Project } from "@/store/projectStore";

import { useShareProjectDialog } from "../../Sharing/ProjectShareState";
import { shareErrorMessage } from "../../Sharing/shareErrors";
import { canShareProject } from "../../Sharing/shareTargets";

interface EditProjectDialogProps {
  project: Project;
  onRename: (name: string) => Promise<void>;
  onClose: () => void;
}

export function EditProjectDialog({ project, onRename, onClose }: EditProjectDialogProps) {
  const ids = { form: useId(), name: useId() };
  const [name, setName] = useState(project.name);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const share = useShareProjectDialog();
  const shared = project.visibility === "org";
  const Icon = shared ? Users : Lock;
  const trimmed = name.trim();

  const save = async (event: FormEvent) => {
    event.preventDefault();
    if (!trimmed || saving) return;
    setError("");
    setSaving(true);
    try {
      if (trimmed !== project.name) await onRename(trimmed);
      onClose();
    } catch (err) {
      logger.error("[EditProjectDialog] Failed to save project", err);
      setError(shareErrorMessage(err, "Could not rename the project"));
    } finally {
      setSaving(false);
    }
  };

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
            {saving ? "Saving…" : "Save"}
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

        {canShareProject(project) ? (
          <div className="flex items-center justify-between gap-3 rounded-lg border border-border px-3 py-2.5" data-testid="edit-project-access">
            <span className="flex min-w-0 flex-col">
              <span className="font-medium text-foreground">Who can open it</span>
              <span className="flex items-center gap-1.5 text-meta text-muted-foreground">
                <Icon className="size-3.5 shrink-0" aria-hidden="true" />
                <span className="truncate">{shared ? `Everyone in ${share.orgName(project)}` : "Only you"}</span>
              </span>
            </span>
            <Button variant="outline" size="sm" onClick={() => share.openShare(project)} data-testid="edit-project-share">
              Share…
            </Button>
          </div>
        ) : null}
        {error && (
          <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-meta text-destructive-ink">
            {error}
          </p>
        )}
      </form>
      {share.dialog}
    </Modal>
  );
}
