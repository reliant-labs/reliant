// Copyright (c) 2026 Reliant Labs

/**
 * An agent's request to publish, take down, cancel or change a status page
 * notice (manage_status_notice), as the app reads it.
 *
 * The approval carries the control plane's GrantStatusNoticeRequest in the
 * protobuf JSON form (`approval.statusNotice.grantRequestJson`). The card
 * shows all of it and sends it back unchanged to be granted, so it is read
 * strictly: what this app doesn't know it can't show, and so can't approve.
 */

import { fromJsonString } from "@bufbuild/protobuf";

import {
  GrantStatusNoticeRequestSchema,
  StatusComponentState,
  StatusIncidentImpact,
  StatusIncidentStatus,
  StatusMaintenanceStatus,
  StatusNoticeAction,
  type GrantStatusNoticeRequest,
  type StatusNoticeContent,
} from "@/gen/controlplane/services/status/v1/status_pb";

/** The five card titles (internal/llm/tools/status_notice_publish.go statusNoticeCardTitle). */
const TITLE =
  /^(?:Publish a status notice|Take down a status notice|Cancel a maintenance window|End a maintenance window now|Change a maintenance window) on .+$/;

/** For a surface that has only an approval's title, such as the Inbox. */
export function isStatusNoticeTitle(title: string): boolean {
  return TITLE.test(title);
}

export type StatusNoticeVerb = "publish" | "hide" | "cancel" | "change" | "end";

export interface StatusNotice {
  verb: StatusNoticeVerb;
  /** What is granted, exactly as the agent's call prepared it. */
  request: GrantStatusNoticeRequest;
  shown: StatusNoticeContent;
}

const VERBS: Partial<Record<StatusNoticeAction, StatusNoticeVerb>> = {
  [StatusNoticeAction.PUBLISH_UPDATE]: "publish",
  [StatusNoticeAction.HIDE_UPDATE]: "hide",
  [StatusNoticeAction.CANCEL_MAINTENANCE]: "cancel",
  [StatusNoticeAction.UPDATE_MAINTENANCE]: "change",
};

/** The notice a card asks about, or null when this app can't show all of it. */
export function parseStatusNotice(grantRequestJson: string): StatusNotice | null {
  let request: GrantStatusNoticeRequest;
  try {
    request = fromJsonString(GrantStatusNoticeRequestSchema, grantRequestJson);
  } catch {
    return null;
  }
  const { shown } = request;
  let verb = VERBS[request.action];
  // The card does not ask for a standing permission, so it must not grant one.
  if (!verb || !shown || request.allowWithoutAsking) return null;
  if (verb === "change") {
    if (!shown.after) return null;
    if (shown.after.endsNow || request.change?.endNow) verb = "end";
  }
  const states = [...shown.components, ...(shown.after?.components ?? [])].map((c) => c.overrideState);
  const known =
    StatusIncidentImpact[shown.impact] !== undefined &&
    StatusIncidentStatus[shown.status] !== undefined &&
    StatusMaintenanceStatus[shown.maintenanceStatus] !== undefined &&
    states.every((state) => StatusComponentState[state] !== undefined);
  return known ? { verb, request, shown } : null;
}
