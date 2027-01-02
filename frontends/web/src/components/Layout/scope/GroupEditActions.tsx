// Copyright (c) 2026 Reliant Labs

/**
 * The page bar's folder actions (mockups-nav nav-zoom-A.png), while a folder is
 * the level on screen: Share (the projects in it, ShareDialog) and Edit folder
 * (useCanEditFolder says who gets it). A phone's bar has no room for both
 * beside the folder's name, so there Share is in the folder's menu
 * (ScopeBreadcrumb); the Projects page's Home has no such menu and keeps it.
 */

import { Pencil, Users } from "lucide-react";

import Button from "@/components/forge-ui/button";

import { useShareProjectDialog } from "../../Sharing/ProjectShareState";
import { canShareFolder } from "../../Sharing/shareTargets";
import { openGroupEditor } from "./groupEditorStore";
import { useScopeGroups, useScopeNow } from "./scopeActions";
import { useCanEditFolder } from "./useCanEditFolder";

export function GroupEditActions({ shareOnPhone = false }: { shareOnPhone?: boolean }) {
  const now = useScopeNow();
  const { groups } = useScopeGroups();
  const share = useShareProjectDialog();
  const canEditFolder = useCanEditFolder();
  if (now.lens?.kind !== "group" || now.scope?.mode !== "many") return null;
  const groupId = now.lens.groupId;
  const group = groups.find((candidate) => candidate.id === groupId);
  if (!group) return null;
  return (
    <>
      {canShareFolder(group) && (
        <Button className={shareOnPhone ? undefined : "max-sm:hidden"} variant="outline" size="sm" leftIcon={<Users className="size-3.5" aria-hidden="true" />} onClick={() => share.openFolderShare(group)} aria-label={`Share ${group.name}`} data-testid="scope-share-group">
          <span className="max-sm:sr-only">Share</span>
        </Button>
      )}
      {canEditFolder(group) && (
        <Button variant="outline" size="sm" leftIcon={<Pencil className="size-3.5" aria-hidden="true" />} onClick={() => openGroupEditor({ mode: "edit", group })} data-testid="scope-edit-group">
          <span className="max-sm:sr-only">Edit folder</span>
        </Button>
      )}
      {share.dialog}
    </>
  );
}
