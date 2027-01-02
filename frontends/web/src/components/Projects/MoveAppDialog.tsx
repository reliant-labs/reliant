// Copyright (c) 2025 Reliant Labs

/**
 * Give an app to another project (ProjectService.SetAppProject): the way out of
 * a project that can't move orgs because it owns an app, and the way to fix an
 * app linked to the wrong project. It changes which project holds the app and
 * nothing else.
 *
 * The picker lists the person's own projects in the app's org; the server
 * decides who may.
 */
import { useMemo, useState } from "react";
import { Loader2 } from "lucide-react";

import { userMessage } from "@reliantlabs/forge-web-runtime";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { useProjectCatalog } from "@/hooks/project-catalog-queries";
import { useSetAppProject } from "@/hooks/project-service-hooks_gen";
import { logger } from "@/lib/logger";
import { formatAbsoluteTime } from "@/lib/relativeTime";
import { toast } from "@/lib/toast-manager";
import type { ProjectCatalogRow } from "@/services/projects/catalog";

import { isUnimplemented, useAppMoveSupport } from "./appMove";

export interface MoveAppDialogProps {
  /** The app, and when it may be purged if it is scheduled for deletion. */
  app: { name: string; purgeAfter?: string };
  /** The project that holds it now. */
  fromProjectId: string;
  /** That project's org; undefined uses the tab's. */
  orgId: string | undefined;
  onClose: () => void;
  onMoved?: () => void;
}

export function MoveAppDialog({ app, fromProjectId, orgId, onClose, onMoved }: MoveAppDialogProps) {
  const { catalog, isLoading, error: catalogError, refetch } = useProjectCatalog(orgId);
  const mine = useMemo(
    () =>
      (catalog?.rows ?? [])
        .filter((r): r is ProjectCatalogRow => r.kind === "project" && !r.shared && r.key !== fromProjectId)
        .sort((a, b) => a.name.localeCompare(b.name)),
    [catalog, fromProjectId],
  );
  const [picked, setPicked] = useState("");
  const [error, setError] = useState<string | null>(null);
  const move = useSetAppProject();
  const markUnsupported = useAppMoveSupport((s) => s.markUnsupported);
  const moving = move.isPending;
  // The only other project is the obvious choice.
  const to = picked || (mine.length === 1 ? mine[0].key : "");

  async function submit() {
    if (!to) return;
    setError(null);
    try {
      await move.mutateAsync({ appName: app.name, projectId: to, expectedProjectId: fromProjectId });
      toast.notify(`Moved ${app.name} to ${mine.find((r) => r.key === to)?.name ?? "the project"}`);
      onMoved?.();
      onClose();
    } catch (err) {
      logger.error("[MoveApp] move failed", err);
      if (isUnimplemented(err)) {
        markUnsupported();
        toast.error("This server can’t move apps between projects yet.");
        onClose();
        return;
      }
      // Whatever refused it, what is on screen may be stale.
      refetch();
      setError(userMessage(err, "The app was not moved. Please try again."));
    }
  }

  return (
    <Modal open onClose={moving ? () => {} : onClose} title={`Move ${app.name} to another project`} size="sm">
      <div className="forge-ui space-y-4 p-1" data-testid="move-app-dialog">
        {isLoading && !catalog ? (
          <div className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
            Loading your projects…
          </div>
        ) : catalogError && !catalog ? (
          <p className="text-sm text-destructive-ink" role="alert">
            {userMessage(catalogError, "Could not load your projects. Please try again.")}
          </p>
        ) : mine.length === 0 ? (
          <p className="text-sm text-muted-foreground">You have no other project in this organization. Add one, then move the app to it.</p>
        ) : (
          <div>
            <label htmlFor="move-app-project" className="mb-1.5 block text-sm font-medium">
              Move to
            </label>
            <select
              id="move-app-project"
              className="w-full rounded-md border border-border bg-background px-3 py-2 text-sm"
              value={to}
              disabled={moving}
              onChange={(e) => {
                setPicked(e.target.value);
                setError(null);
              }}
            >
              <option value="" disabled>
                Choose a project
              </option>
              {mine.map((r) => (
                <option key={r.key} value={r.key}>
                  {r.name}
                </option>
              ))}
            </select>
          </div>
        )}

        <p className="text-sm text-muted-foreground">
          Moves the app and its environments to this project. Nothing is redeployed. Project sharing doesn’t limit who sees
          the app.
        </p>
        {app.purgeAfter && (
          <p className="text-sm text-muted-foreground">
            {app.name} stays scheduled for deletion, and is purged on or after {formatAbsoluteTime(app.purgeAfter)}.
          </p>
        )}

        {error && (
          <div className="rounded-lg border border-destructive/20 bg-destructive/10 p-3" role="alert">
            <p className="text-sm text-destructive-ink">{error}</p>
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <Button variant="ghost" onClick={onClose} disabled={moving}>
            Cancel
          </Button>
          <Button
            variant="primary"
            onClick={() => void submit()}
            disabled={!to || moving}
            leftIcon={moving ? <Loader2 className="h-3 w-3 animate-spin" /> : undefined}
            data-testid="move-app-confirm-button"
          >
            {moving ? "Moving…" : "Move app"}
          </Button>
        </div>
      </div>
    </Modal>
  );
}
