// Copyright (c) 2025 Reliant Labs

/**
 * Who may be offered a share toggle, decided once for every menu that offers
 * one (the chat header, a chat row in the sidebar, the project lists), and who
 * may stop sharing a saved workflow (the Workflows library).
 * The server is the authority (SharingService refuses anyone else); these
 * keep a menu from offering what it would refuse.
 */

import { canShareChat as ownsOrgChat } from "@reliantlabs/app-core/chat-sharing";

import { hasControlPlane } from "@/services/controlPlane/config";

/** The org's name for `orgId`, else a generic one. */
export function orgNameOf(orgs: readonly { id: string; name: string }[], orgId: string | undefined): string {
  return orgs.find((org) => org.id === orgId)?.name ?? "your organization";
}

/** Whether sharing is wired up at all: it goes through the control plane. */
export function sharingAvailable(): boolean {
  return hasControlPlane;
}

/**
 * Whether the caller may share this chat: only its owner (a viewer reads
 * someone else's shared chat), and only a chat of an org, with a control
 * plane to share through (SetChatVisibility).
 */
export function canShareChat(chat: { orgId?: string; viewerAccess?: boolean } | null | undefined): boolean {
  return sharingAvailable() && ownsOrgChat(chat);
}

/**
 * Whether the caller may share this project, or stop sharing it: only its
 * owner (a viewer reads someone else's shared project), only a project of an
 * org, with a control plane to share through (SetProjectVisibility). Every
 * surface that offers the project's share toggle asks this
 * (ProjectSharingSection, the project lists, the project's header).
 */
export function canShareProject(project: { org_id?: string; viewer_access?: boolean } | null | undefined): boolean {
  return sharingAvailable() && !!project && !project.viewer_access && !!project.org_id;
}

/**
 * Whether a folder has a Share button: it shares the projects in it with the
 * folder's org, so there must be one, and a control plane to share through.
 */
export function canShareFolder(group: { orgId: string | null }): boolean {
  return sharingAvailable() && !!group.orgId;
}

/**
 * The id of the caller's saved workflow that is shared with its org, to make
 * private (SetWorkflowDraftSharing), else null. The app no longer offers to
 * share one, so only one shared earlier, or by an older client, has anything
 * to stop. ListWorkflows answers only the owner's saved workflows (source
 * "user").
 */
export function sharedWorkflowDraftId(
  workflow: { source?: string; draftId?: string; shared?: boolean } | null | undefined,
): string | null {
  if (!sharingAvailable() || workflow?.source !== "user" || !workflow.shared) return null;
  return workflow.draftId || null;
}
