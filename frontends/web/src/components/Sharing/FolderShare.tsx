// Copyright (c) 2026 Reliant Labs

/**
 * The Share dialog of a folder: a folder has no access setting of its own, so
 * sharing one is sharing the projects in it. The person's own private ones are
 * listed with nothing ticked; other people's can only be shared by their
 * owners. Sharing from a folder only its owner sees also shows its name, and
 * the dialog says so.
 *
 * Someone who may edit the folder sends one request for the ticked projects
 * (folderRequest). Anyone else may not change the folder, so each ticked
 * project is shared on its own, and a failure says which were and which were
 * not.
 */

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { useUpdateProjectGroup } from "@/hooks/project-group-service-hooks_gen";
import { useProjectGroups } from "@/hooks/project-group-queries";
import { projectServiceKeys } from "@/hooks/project-service-hooks_gen";
import { useSetProjectShared } from "@/hooks/sharing-queries";
import { sharingServiceKeys } from "@/hooks/sharing-service-hooks_gen";
import { useActiveOrg } from "@/hooks/useOrgs";
import { folderRequest, type ScopeGroup } from "@/lib/projectGroups";
import { toast } from "@/lib/toast-manager";
import type { ProjectCatalogRow } from "@/services/projects/catalog";

import { ProjectMark } from "../Layout/ProjectMark";
import { useSelectorCatalog } from "../Projects/ProjectSelector";
import { useOwnOrgProjects } from "./ownProjects";
import { PROJECT_APPS_NOTE, ProjectDisclosure } from "./ProjectDisclosure";
import { shareErrorMessage } from "./shareErrors";
import { orgNameOf } from "./shareTargets";

/** Said once, where sharing a project in a folder is chosen. */
export const FOLDER_NAME_NOTE = "People who can open a project in this folder also see the folder’s name.";
/** The same, for a folder only its owner sees: sharing from it changes that. */
export const PRIVATE_FOLDER_SHARE_NOTE = "Only you see this folder now. Sharing also shows its name to people who can open a project in it.";

const projectCount = (n: number) => `${n} ${n === 1 ? "project" : "projects"}`;

export function FolderShare({ group: opened, onClose }: { group: ScopeGroup; onClose: () => void }) {
  // The folder as it is now: a refused change re-reads it.
  const { groups } = useProjectGroups();
  const group = groups?.find((candidate) => candidate.id === opened.id) ?? opened;
  const { orgs } = useActiveOrg();
  const orgName = orgNameOf(orgs, group.orgId ?? undefined);
  const own = useOwnOrgProjects(group.orgId);
  const { catalog } = useSelectorCatalog(undefined);
  const queryClient = useQueryClient();
  const update = useUpdateProjectGroup({ meta: { silenceErrorToast: true } });
  const sharing = useSetProjectShared();
  const [ticked, setTicked] = useState<readonly string[]>([]);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const inFolder = group.memberIds.flatMap((id) => own.projects.find((project) => project.id === id) ?? []);
  const candidates = inFolder.filter((project) => project.visibility !== "org");
  const alreadyShared = inFolder.filter((project) => project.visibility === "org");
  const others = group.memberIds.flatMap(
    (id) => catalog?.rows.find((row): row is ProjectCatalogRow => row.kind === "project" && row.shared && row.project.id === id) ?? [],
  );
  const chosen = candidates.filter((project) => ticked.includes(project.id));

  const reload = () => {
    void queryClient.invalidateQueries({ queryKey: projectServiceKeys.all });
    void queryClient.invalidateQueries({ queryKey: sharingServiceKeys.all });
  };

  const shareThroughFolder = async () => {
    const res = await update.mutateAsync(folderRequest({ kind: "share", group, projectIds: chosen.map((project) => project.id) }));
    reload();
    toast.success(`Shared ${projectCount(res.sharedProjectIds.length)} with ${orgName}`);
    onClose();
  };

  // One call each: the folder is not theirs to change.
  const shareOneByOne = async () => {
    const done: string[] = [];
    const failed: string[] = [];
    let reason = "";
    for (const project of chosen) {
      try {
        await sharing.share(project.id);
        done.push(project.name);
      } catch (err) {
        failed.push(project.name);
        reason ||= shareErrorMessage(err, "the server did not say why");
      }
    }
    if (failed.length === 0) {
      toast.success(`Shared ${projectCount(done.length)} with ${orgName}`);
      onClose();
      return;
    }
    setError(`${done.length > 0 ? `Shared: ${done.join(", ")}. ` : ""}Not shared: ${failed.join(", ")}. ${reason}`);
  };

  const confirm = async () => {
    setError("");
    setSaving(true);
    try {
      await (group.canEdit ? shareThroughFolder() : shareOneByOne());
    } catch (err) {
      if (err instanceof ConnectError && err.code === Code.Aborted) {
        void queryClient.invalidateQueries();
        setError("The folder changed while you were sharing it. Check the list and try again.");
      } else {
        setError(shareErrorMessage(err, "Could not share these projects"));
      }
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      title={`Share projects in ${group.name}`}
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={onClose} disabled={saving}>
            {candidates.length === 0 ? "Close" : "Cancel"}
          </Button>
          {candidates.length > 0 && (
            <Button variant="primary" onClick={() => void confirm()} disabled={chosen.length === 0 || saving} data-testid="share-folder-confirm">
              {saving ? "Saving…" : chosen.length === 0 ? `Share with ${orgName}` : `Share ${projectCount(chosen.length)} with ${orgName}`}
            </Button>
          )}
        </div>
      }
    >
      <div className="space-y-4 text-ui">
        {own.isLoading ? (
          <p className="text-muted-foreground" role="status">
            Loading…
          </p>
        ) : candidates.length === 0 ? (
          <p className="text-muted-foreground" data-testid="share-folder-none">
            You have no private projects in this folder.
          </p>
        ) : (
          <fieldset>
            <legend className="mb-2 font-medium text-foreground">Your private projects</legend>
            <ul className="max-h-60 overflow-y-auto rounded-lg border border-border" data-testid="share-folder-candidates">
              {candidates.map((project) => (
                <li key={project.id} className="[&+&]:border-t [&+&]:border-border-subtle">
                  <label className="flex h-10 cursor-pointer items-center gap-2.5 px-3 hover:bg-foreground/5">
                    <input
                      type="checkbox"
                      className="size-4 accent-primary"
                      checked={ticked.includes(project.id)}
                      onChange={() => setTicked((prev) => (prev.includes(project.id) ? prev.filter((id) => id !== project.id) : [...prev, project.id]))}
                    />
                    <ProjectMark name={project.name} id={project.id} className="size-5 text-meta" />
                    <span className="min-w-0 flex-1 truncate text-foreground">{project.name}</span>
                  </label>
                </li>
              ))}
            </ul>
          </fieldset>
        )}
        {alreadyShared.length > 0 && (
          <p className="text-meta text-muted-foreground">
            Already open to everyone in {orgName}: {alreadyShared.map((project) => project.name).join(", ")}.
          </p>
        )}
        {others.length > 0 && (
          <p className="text-meta text-muted-foreground" data-testid="share-folder-others">
            Other people’s projects: {others.map((row) => row.name).join(", ")}. Only their owners can share these.
          </p>
        )}
        {candidates.length > 0 && (
          <>
            <ProjectDisclosure />
            <p className="text-meta text-muted-foreground">Sharing a project shares none of its chats. {PROJECT_APPS_NOTE}</p>
            {group.visibility === "org" ? (
              <p className="text-meta text-muted-foreground">{FOLDER_NAME_NOTE}</p>
            ) : (
              // A change to who sees the folder, not a standing fact: said apart, in full ink.
              <p className="text-meta text-foreground">{PRIVATE_FOLDER_SHARE_NOTE}</p>
            )}
          </>
        )}
        {error && (
          <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-meta text-destructive-ink">
            {error}
          </p>
        )}
      </div>
    </Modal>
  );
}
