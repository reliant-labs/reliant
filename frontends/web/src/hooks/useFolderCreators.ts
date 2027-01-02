// Copyright (c) 2026 Reliant Labs

/**
 * Who made each folder that shares its name with another, by folder id
 * (lib/projectGroups.ts creatorsOfNamesakes). The org's roster is read only
 * when two folders do.
 */

import { useMemo } from "react";

import { useOrgMemberNames } from "@/hooks/sharing-queries";
import { creatorsOfNamesakes, type ScopeGroup } from "@/lib/projectGroups";
import { useAuthStore } from "@/store/authStore";

const NONE: ReadonlyMap<string, string> = new Map();

export function useFolderCreators(groups: readonly ScopeGroup[] | undefined): ReadonlyMap<string, string> {
  const selfId = useAuthStore((state) => state.user?.id);
  const repeated = useMemo(() => {
    const names = (groups ?? []).map((group) => group.name.trim().toLowerCase());
    return names.length !== new Set(names).size;
  }, [groups]);
  const names = useOrgMemberNames(repeated ? (groups?.[0]?.orgId ?? null) : null);
  return useMemo(() => (repeated ? creatorsOfNamesakes(groups ?? [], names, selfId) : NONE), [repeated, groups, names, selfId]);
}
