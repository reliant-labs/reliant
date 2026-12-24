// Copyright (c) 2025 Reliant Labs

import { useCallback, useMemo } from "react";
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";

import { currentSessionOwner, isCurrentSessionOwner, type SessionOwner } from "../lib/auth/sessionOwner";
import { useOrgScope } from "../lib/orgScope";
import { readSettingFromServer, writeStringSetting } from "../lib/settingsPersistence";
import {
  DEFAULT_SIDEBAR_PROJECT_PREFS,
  parseSidebarProjectSettings,
  SIDEBAR_PROJECTS_KEY,
  sidebarProjectPrefsFor,
  withSidebarProjectChange,
  type SidebarProjectChange,
  type SidebarProjectPrefs,
  type SidebarProjectSettings,
} from "../lib/sidebarProjectPrefs";
import { settingsSync } from "../services/settingsSync";
import { appRowKey } from "../services/projects/catalog";
import { SAMPLE_APP } from "../components/Forge/Sample/sampleApp";

const SAMPLE_ROW_KEY = appRowKey(SAMPLE_APP);

export const sidebarProjectPrefsKey = ["sidebar-project-prefs"] as const;

/**
 * The setting as last read or written in this tab, for a reader outside React
 * (the keyboard navigation store): the query's data, else the settings cache.
 */
export function cachedSidebarProjectSettings(qc: QueryClient): SidebarProjectSettings {
  return (
    qc.getQueryData<SidebarProjectSettings>(sidebarProjectPrefsKey) ??
    parseSidebarProjectSettings(settingsSync.getSettingFromCache(SIDEBAR_PROJECTS_KEY)?.value)
  );
}

/** Work started for one account, refused because the page now acts for another. */
class StaleOwnerError extends Error {
  constructor() {
    super("The account this change was made for is no longer signed in");
    this.name = "StaleOwnerError";
  }
}

function assertCurrentOwner(owner: SessionOwner): void {
  if (!isCurrentSessionOwner(owner)) throw new StaleOwnerError();
}

/**
 * `owner`'s stored document, read from the server. A failed read throws, and
 * so does one that answers after the page began acting for someone else.
 */
async function readStoredSettings(owner: SessionOwner): Promise<SidebarProjectSettings> {
  const read = await readSettingFromServer(SIDEBAR_PROJECTS_KEY, owner);
  assertCurrentOwner(owner);
  if (read.status === "error") throw new Error("Could not load your sidebar project choices");
  return parseSidebarProjectSettings(read.status === "found" ? read.value : undefined);
}

interface ChangeVars {
  change: SidebarProjectChange;
  /** The org the change was made in, captured when it started. */
  orgId: string | null;
  /** The account the change was made for, captured when it started. */
  owner: SessionOwner;
}

export interface SidebarProjectPrefsView {
  /** The active org's choices; the defaults until the setting is read. */
  prefs: SidebarProjectPrefs;
  /** Whether a change can be saved: the org is known and the setting was read. */
  writable: boolean;
  /** The setting could not be read: the choices shown are the defaults. */
  loadFailed: boolean;
  /** Read the setting again after a failure. */
  retry: () => void;
  setPinned: (projectId: string, on: boolean) => void;
  setHidden: (projectId: string, on: boolean) => void;
  /** Hide or unhide several rows in one write. */
  setHiddenMany: (projectIds: readonly string[], on: boolean) => void;
  setShowAll: (on: boolean) => void;
  /** Remember the chat list's project filter ([] for every project). */
  setFilter: (projectIds: readonly string[]) => void;
  /** Where a fresh tab opens ("" for where I left off). */
  setDefaultScope: (value: string) => void;
  setShowUngrouped: (on: boolean) => void;
}

/**
 * The person's sidebar project choices in the tab's org (the user setting
 * `sidebar.projects`, lib/sidebarProjectPrefs), and setters.
 *
 * The setting is one document holding every org's entry, so a write rewrites
 * all of it. Two rules keep a write from erasing anything:
 *   - No change is accepted until the document has been read: a failed read
 *     is an error with a retry, never "nothing stored", which the next change
 *     would write over every org's choices.
 *   - Each change re-reads the stored document from the server right before
 *     it writes, and changes only its own org's entry in what it read. The
 *     settings API has no compare-and-set (no version or precondition on a
 *     write), so this narrows a race between tabs to the read-to-write gap
 *     rather than closing it. Changes from this tab run one at a time.
 *
 * A change shows at once. A write that does not land (writeStringSetting
 * rejects) puts back what was shown before it and reads the server again.
 *
 * Every read and change belongs to the account it was started for (a
 * SessionOwner captured then and carried through read → merge → write): a
 * queued or delayed one that finds the page acting for someone else sends
 * nothing and publishes nothing, into this query or the settings cache. The
 * account switch cleared the query client, so there is nothing to restore.
 */
export function useSidebarProjectPrefs(): SidebarProjectPrefsView {
  const qc = useQueryClient();
  const { ready, orgId } = useOrgScope();
  const q = useQuery({
    queryKey: sidebarProjectPrefsKey,
    queryFn: () => readStoredSettings(currentSessionOwner()),
    // The app read every setting as it started, moments before the sidebar
    // mounts. Past staleTime that answer only shows until this read lands, and
    // a change re-reads the document whatever is shown.
    initialData: () => {
      const read = settingsSync.userSettingAtStartup(SIDEBAR_PROJECTS_KEY);
      return read ? parseSidebarProjectSettings(read.value) : undefined;
    },
    initialDataUpdatedAt: () => settingsSync.userSettingAtStartup(SIDEBAR_PROJECTS_KEY)?.at,
    staleTime: 30_000,
    retry: false,
  });
  const m = useMutation({
    // One at a time, so each re-read sees the write before it.
    scope: { id: "sidebar-project-prefs" },
    mutationFn: async ({ change, orgId: changeOrgId, owner }: ChangeVars) => {
      assertCurrentOwner(owner);
      const next = withSidebarProjectChange(await readStoredSettings(owner), changeOrgId, change);
      // Refused before sending; writeStringSetting and the transport check again.
      assertCurrentOwner(owner);
      await writeStringSetting(SIDEBAR_PROJECTS_KEY, JSON.stringify(next), owner);
      return next;
    },
    onMutate: async ({ change, orgId: changeOrgId, owner }: ChangeVars) => {
      // A read in flight would land over the change.
      await qc.cancelQueries({ queryKey: sidebarProjectPrefsKey });
      if (!isCurrentSessionOwner(owner)) return { prev: undefined };
      const prev = qc.getQueryData<SidebarProjectSettings>(sidebarProjectPrefsKey);
      if (prev) qc.setQueryData(sidebarProjectPrefsKey, withSidebarProjectChange(prev, changeOrgId, change));
      return { prev };
    },
    onSuccess: (stored, { owner }) => {
      if (isCurrentSessionOwner(owner)) qc.setQueryData(sidebarProjectPrefsKey, stored);
    },
    onError: (_error, { owner }, ctx) => {
      if (!isCurrentSessionOwner(owner)) return;
      if (ctx?.prev) qc.setQueryData(sidebarProjectPrefsKey, ctx.prev);
      void qc.invalidateQueries({ queryKey: sidebarProjectPrefsKey });
    },
  });
  const { mutate } = m;
  const writable = ready && q.isSuccess;
  const change = useCallback(
    (c: SidebarProjectChange) => {
      // The forge tour's sample app (listed only while the tour walks it) is
      // never written into the person's settings.
      if ((c.kind === "pin" || c.kind === "hide") && c.projectId === SAMPLE_ROW_KEY) return;
      const next = c.kind === "hideMany" ? { ...c, projectIds: c.projectIds.filter((id) => id !== SAMPLE_ROW_KEY) } : c;
      if (next.kind === "hideMany" && next.projectIds.length === 0) return;
      // The org and the account are the ones current when the change starts,
      // never ones read later.
      if (writable) mutate({ change: next, orgId, owner: currentSessionOwner() });
    },
    [writable, mutate, orgId],
  );
  const prefs = useMemo(
    () => (ready && q.data ? sidebarProjectPrefsFor(q.data, orgId) : DEFAULT_SIDEBAR_PROJECT_PREFS),
    [q.data, ready, orgId],
  );
  const { refetch } = q;
  return useMemo(
    () => ({
      prefs,
      writable,
      loadFailed: q.isError && !q.data,
      retry: () => void refetch(),
      setPinned: (projectId, on) => change({ kind: "pin", projectId, on }),
      setHidden: (projectId, on) => change({ kind: "hide", projectId, on }),
      setHiddenMany: (projectIds, on) => change({ kind: "hideMany", projectIds, on }),
      setShowAll: (on) => change({ kind: "showAll", on }),
      setFilter: (projectIds) => change({ kind: "filter", projectIds }),
      setDefaultScope: (value) => change({ kind: "defaultScope", value }),
      setShowUngrouped: (on) => change({ kind: "showUngrouped", on }),
    }),
    [prefs, writable, q.isError, q.data, refetch, change],
  );
}
