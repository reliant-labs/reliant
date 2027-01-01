/**
 * Which tool calls stay on screen, each as a row of its own at its place in
 * the transcript, instead of inside a fold: the ones the person has to see or
 * act on.
 *
 * - `question`: ask_user (answered or not — the card carries the answer);
 * - `machine`: request_machine, the offer to connect a machine;
 * - `wait`: a wait the chat is parked on (wait_for), unless it was refused;
 * - `approval`: a call waiting on the person's approval;
 * - `media`: a generation tool's image or video, the result asked for;
 * - `spawn`: a spawned sub-agent (a message to one or a check on one is work);
 * - `automation`: a drafted automation, once its draft is back;
 * - `deploy`: a deploy that put something live.
 *
 * `approval`, `automation` and `deploy` depend on a result or an approval, so
 * a call can move out of its fold when one arrives (and back into it once an
 * approval settles).
 */
import { deployOfToolCall } from "./deploy-command";
import { isSpawnTool } from "./spawn-tool";
import { toolBaseName } from "./tool-action";
import { isRequestMachineTool } from "./tool-formatters";

export type SurfacedKind =
  | "question"
  | "machine"
  | "wait"
  | "approval"
  | "media"
  | "spawn"
  | "automation"
  | "deploy";

/** Which kinds a client draws as a row; one it does not stays in its fold. */
export type SurfacedToolPolicy = Record<SurfacedKind, boolean> & {
  /**
   * A wait or machine request whose call failed, was cancelled or denied, and
   * a wait whose call id is reused, stays work. For a client whose row only
   * states what is outstanding: it would say so of a call that asks nothing.
   */
  dropRefused: boolean;
};

export const WAIT_FOR_TOOL = "wait_for";

export function isWaitForTool(name: string | undefined): boolean {
  return name === WAIT_FOR_TOOL;
}

/** Reliant's own tool, by its exact name: another MCP server's is mcp__<server>__draft_automation. */
export function isDraftAutomationTool(name: string): boolean {
  return name === "draft_automation";
}

/**
 * Tools whose media IS the result the user asked for. Their calls stay on
 * screen as rows of their own; any other tool's media (a browser screenshot,
 * a viewed image file) is a record of work and stays in the fold.
 * present_image is the agent showing the user a picture on purpose, so it is
 * one of them.
 */
const SURFACED_MEDIA_TOOLS = new Set(["generate_image", "generate_video", "present_image"]);

export function isSurfacedMediaTool(toolName: string): boolean {
  return SURFACED_MEDIA_TOOLS.has(toolBaseName(toolName).toLowerCase());
}

/** ApprovalStatus.PENDING (approval.proto). */
const APPROVAL_PENDING = 1;

const REFUSED = new Set(["failed", "denied", "cancelled"]);

export interface SurfacedCandidate {
  call: { name: string; input?: Record<string, unknown> | string };
  result?: { content: string; is_error?: boolean };
  approval?: { status: number };
  /** Lifecycle status of the call, where the client knows it. */
  status?: string;
  /** The call id names more than one call in the loaded history. */
  ambiguous?: boolean;
}

/** The kind of row this call gets under `policy`, or null: it is work. */
export function surfacedKind(
  { call, result, approval, status, ambiguous }: SurfacedCandidate,
  policy: SurfacedToolPolicy,
): SurfacedKind | null {
  if (call.name === "ask_user" && policy.question) return "question";
  const refused = REFUSED.has(status ?? "");
  if (isRequestMachineTool(call.name) && policy.machine) {
    return policy.dropRefused && (refused || result?.is_error) ? null : "machine";
  }
  if (isWaitForTool(call.name)) {
    if (!policy.wait || result?.is_error) return null;
    return policy.dropRefused && (ambiguous || refused) ? null : "wait";
  }
  if (approval?.status === APPROVAL_PENDING && policy.approval) return "approval";
  if (isSurfacedMediaTool(call.name) && policy.media) return "media";
  if (isSpawnTool(call.name) && policy.spawn) return "spawn";
  if (isDraftAutomationTool(call.name)) {
    return policy.automation && result && !result.is_error ? "automation" : null;
  }
  return policy.deploy && deployOfToolCall(call.name, call.input, result) !== null ? "deploy" : null;
}
