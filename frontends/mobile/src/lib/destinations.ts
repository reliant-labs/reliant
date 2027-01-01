import { workNavigation } from "@reliantlabs/app-core/work-navigation";

// Canonical web paths for the destinations the native shell understands or may
// eventually present. These are not Expo routes and do not navigate by themselves.
export type Destination =
  | { kind: "chats"; orgSegment?: string }
  | { kind: "chat"; chatId: string; orgSegment?: string }
  | { kind: "inbox"; orgSegment?: string }
  | { kind: "runs"; orgSegment?: string }
  | { kind: "run"; runId: string; orgSegment?: string };

const ID = /^[A-Za-z0-9_-]{1,64}$/;
const ORG = /^[A-Za-z0-9_-]{1,192}$/;

/** Parse only supported pathnames, never URLs, query strings or fragments. */
export function parseDestination(path: string): Destination | null {
  if (path.length > 512) return null;
  let route = path;
  let orgSegment: string | undefined;
  if (path.startsWith("/o/")) {
    const match = /^\/o\/((?:[A-Za-z0-9_-]|%[0-9A-Fa-f]{2}){1,192})(\/.*)?$/.exec(path);
    if (!match) return null;
    try {
      orgSegment = decodeURIComponent(match[1]);
    } catch {
      return null;
    }
    if (!ORG.test(orgSegment)) return null;
    route = match[2] || "/";
  }
  const org = orgSegment ? { orgSegment } : {};
  if (route === "/") return { kind: "chats", ...org };
  if (route === workNavigation.inbox.path) return { kind: "inbox", ...org };
  if (route === workNavigation.runs.path) return { kind: "runs", ...org };
  const chat = /^\/c\/([A-Za-z0-9_-]{1,64})$/.exec(route);
  if (chat) return { kind: "chat", chatId: chat[1], ...org };
  const run = /^\/workflows\/runs\/([A-Za-z0-9_-]{1,64})$/.exec(route);
  if (run) return { kind: "run", runId: run[1], ...org };
  return null;
}

/** Build the canonical web pathname. Invalid programmatic IDs are rejected. */
export function formatDestination(destination: Destination): string {
  const org = destination.orgSegment;
  if (org !== undefined && !ORG.test(org)) throw new Error("Invalid organization segment");
  let path: string;
  switch (destination.kind) {
    case "chats":
      path = "/";
      break;
    case "chat":
      if (!ID.test(destination.chatId)) throw new Error("Invalid chat ID");
      path = `/c/${destination.chatId}`;
      break;
    case "inbox":
      path = workNavigation.inbox.path;
      break;
    case "runs":
      path = workNavigation.runs.path;
      break;
    case "run":
      if (!ID.test(destination.runId)) throw new Error("Invalid run ID");
      path = `/workflows/runs/${destination.runId}`;
      break;
  }
  return org ? `/o/${encodeURIComponent(org)}${path === "/" ? "" : path}` : path;
}
