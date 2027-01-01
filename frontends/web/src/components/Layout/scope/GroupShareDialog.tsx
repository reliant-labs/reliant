// Copyright (c) 2026 Reliant Labs

/**
 * The group editor's share step (GroupSharePrompt) on its own, for the places
 * that offer to share a group without opening Edit group: the scope
 * switcher's group row, the group's page (GroupShareWarning) and Settings ›
 * Members › Shared. It sends the editor's request: the group (made
 * org-visible if it was not) and the ticked projects in one transaction.
 */

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { useUpdateProjectGroup } from "@/hooks/project-group-service-hooks_gen";
import { projectServiceKeys } from "@/hooks/project-service-hooks_gen";
import { sharingServiceKeys } from "@/hooks/sharing-service-hooks_gen";
import { draftOfGroup, updateGroupRequest, type ScopeGroup } from "@/lib/projectGroups";
import { toast } from "@/lib/toast-manager";

import { GroupSharePrompt, projectCount, shareConfirmLabel } from "./GroupSharePrompt";

interface GroupShareDialogProps {
  group: ScopeGroup;
  orgName: string;
  /** The group's projects that are private to the person (fixed while the dialog is open). */
  candidates: readonly { id: string; name: string }[];
  onClose: () => void;
}

export function GroupShareDialog({ group, orgName, candidates: initial, onClose }: GroupShareDialogProps) {
  const [candidates] = useState(() => initial.map(({ id, name }) => ({ id, name })));
  const [ticked, setTicked] = useState(() => candidates.map((project) => project.id));
  // Pre-ticked when there are projects to share, as the editor's share button does; sharing the group
  // alone leaves it off, as saving the editor does. A tag-rule group has no such setting.
  const [shareAdded, setShareAdded] = useState(() => candidates.length > 0);
  const [becomesShared] = useState(group.visibility !== "org");
  const queryClient = useQueryClient();
  const update = useUpdateProjectGroup({ meta: { silenceErrorToast: true } });

  const confirm = () => {
    const ids = ticked.filter((id) => candidates.some((project) => project.id === id));
    const keepPrivate = candidates.map((project) => project.id).filter((id) => !ids.includes(id));
    const draft = {
      ...draftOfGroup(group),
      visibility: "org" as const,
      shareAddedProjects: group.membership === "explicit" && shareAdded,
    };
    update.mutate(updateGroupRequest(group, draft, ids, keepPrivate), {
      onSuccess: (res) => {
        void queryClient.invalidateQueries({ queryKey: projectServiceKeys.all });
        void queryClient.invalidateQueries({ queryKey: sharingServiceKeys.all });
        const count = res.sharedProjectIds.length;
        if (count > 0) toast.success(`Shared ${projectCount(count)} in ${group.name} with ${orgName}`);
        else if (becomesShared) toast.success(`Shared ${group.name} with ${orgName}`);
        onClose();
      },
    });
  };

  return (
    <Modal
      open
      onClose={onClose}
      size="md"
      title={`Share “${group.name}” with ${orgName}`}
      footer={
        <div className="flex w-full items-center justify-end gap-2">
          <Button variant="ghost" onClick={onClose} disabled={update.isPending}>
            Cancel
          </Button>
          <Button variant="primary" loading={update.isPending} onClick={confirm} data-testid="group-share-confirm">
            {candidates.length === 0 ? "Share group" : shareConfirmLabel({ ticked: ticked.length, becomesShared })}
          </Button>
        </div>
      }
    >
      <div className="px-6 py-4">
        <GroupSharePrompt
          orgName={orgName}
          becomesShared={becomesShared}
          candidates={candidates}
          ticked={ticked}
          onToggle={(id) => setTicked((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))}
          othersPrivate={!!group.hasUnreadableMembers}
          shareAdded={group.membership === "explicit" ? shareAdded : null}
          onShareAdded={setShareAdded}
        />
        {update.error ? (
          <p role="alert" className="mt-4 rounded-md border border-destructive/40 px-3 py-2 text-ui text-destructive-ink">
            {update.error.message.replace(/^\[[a-z_]+\]\s*/, "")}
          </p>
        ) : null}
      </div>
    </Modal>
  );
}
