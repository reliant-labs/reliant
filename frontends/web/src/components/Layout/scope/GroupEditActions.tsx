// Copyright (c) 2026 Reliant Labs

/**
 * The page bar's Edit group (mockups-nav nav-zoom-A.png): shown while a group
 * is the level on screen and the viewer may edit it (ProjectGroup.can_edit:
 * its creator, or an org admin for an org group). Nobody else sees it.
 */

import { Pencil } from "lucide-react";

import Button from "@/components/forge-ui/button";

import { openGroupEditor } from "./groupEditorStore";
import { useScopeGroups, useScopeNow } from "./scopeActions";

export function GroupEditActions() {
  const now = useScopeNow();
  const { groups } = useScopeGroups();
  if (now.lens?.kind !== "group" || now.scope?.mode !== "many") return null;
  const groupId = now.lens.groupId;
  const group = groups.find((candidate) => candidate.id === groupId);
  if (!group?.canEdit) return null;
  return (
    <Button variant="outline" size="sm" leftIcon={<Pencil className="size-3.5" aria-hidden="true" />} onClick={() => openGroupEditor({ mode: "edit", group })} data-testid="scope-edit-group">
      <span className="max-sm:sr-only">Edit group</span>
    </Button>
  );
}
