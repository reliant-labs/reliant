// Copyright (c) 2026 Reliant Labs

/**
 * Whether the editor has anything for the viewer in a folder: they may rename
 * or delete it, or they have projects of their own to add to it or take out
 * (anyone who sees a folder may). A tag-rule folder lists nothing to change.
 */

import { useCallback } from "react";

import { useActiveOrg } from "@/hooks/useOrgs";
import type { ScopeGroup } from "@/lib/projectGroups";

import { useOwnOrgProjects } from "../../Sharing/ownProjects";

export function useCanEditFolder(): (group: ScopeGroup) => boolean {
  const { active } = useActiveOrg();
  const { projects } = useOwnOrgProjects(active?.id);
  const hasOwn = projects.length > 0;
  return useCallback((group: ScopeGroup) => group.canEdit || (hasOwn && group.membership === "explicit"), [hasOwn]);
}
