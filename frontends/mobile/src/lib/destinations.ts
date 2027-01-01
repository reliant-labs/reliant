import { navigation, orgRelativePath } from "@reliantlabs/app-core/navigation";

// Canonical web paths for the destinations the native shell understands or may
// eventually present. These are not Expo routes and do not navigate by themselves.
type OrgPageKind = "alerts" | "issues";
type AppPageKind = "releases" | "vulnerabilities" | "test-runs" | "analytics";

export type Destination =
  | { kind: "chats"; orgSegment?: string }
  | { kind: "chat"; chatId: string; orgSegment?: string }
  | { kind: "inbox"; orgSegment?: string }
  | { kind: "runs"; orgSegment?: string }
  | { kind: "run"; runId: string; orgSegment?: string }
  // Web's personal settings have no org form.
  | { kind: "settings"; orgSegment?: undefined }
  | { kind: OrgPageKind; orgSegment?: string }
  | { kind: AppPageKind; app: string; orgSegment?: string };

const ID = /^[A-Za-z0-9_-]{1,64}$/;
const ORG = /^[A-Za-z0-9_-]{1,192}$/;
const ORG_PAGES: readonly OrgPageKind[] = ["alerts", "issues"];
const APP_PAGES: readonly AppPageKind[] = ["releases", "vulnerabilities", "test-runs", "analytics"];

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
  const inRoute = (canonical: string) => (orgSegment ? orgRelativePath(canonical) : canonical);
  if (route === navigation.chats.path) return { kind: "chats", ...org };
  if (route === navigation.inbox.path) return { kind: "inbox", ...org };
  if (route === navigation.runs.path) return { kind: "runs", ...org };
  if (route === navigation.settings.path) return orgSegment ? null : { kind: "settings" };
  const chat = /^\/c\/([A-Za-z0-9_-]{1,64})$/.exec(route);
  if (chat) return { kind: "chat", chatId: chat[1], ...org };
  if (route.startsWith(`${navigation.runs.path}/`)) {
    const runId = route.slice(navigation.runs.path.length + 1);
    return ID.test(runId) ? { kind: "run", runId, ...org } : null;
  }
  for (const kind of ORG_PAGES) {
    if (route === inRoute(navigation[kind].path)) return { kind, ...org };
  }
  for (const kind of APP_PAGES) {
    const [before, after] = inRoute(navigation[kind].path).split(":app");
    if (!route.startsWith(before) || !route.endsWith(after)) continue;
    const app = route.slice(before.length, -after.length);
    if (ID.test(app)) return { kind, app, ...org };
  }
  return null;
}

/** Build the canonical web pathname. Invalid programmatic IDs are rejected. */
export function formatDestination(destination: Destination): string {
  const org = destination.orgSegment;
  if (org !== undefined && !ORG.test(org)) throw new Error("Invalid organization segment");
  let path: string;
  switch (destination.kind) {
    case "chats":
    case "inbox":
    case "runs":
    case "settings":
    case "alerts":
    case "issues":
      path = navigation[destination.kind].path;
      break;
    case "chat":
      if (!ID.test(destination.chatId)) throw new Error("Invalid chat ID");
      path = `/c/${destination.chatId}`;
      break;
    case "run":
      if (!ID.test(destination.runId)) throw new Error("Invalid run ID");
      path = `${navigation.runs.path}/${destination.runId}`;
      break;
    case "releases":
    case "vulnerabilities":
    case "test-runs":
    case "analytics":
      if (!ID.test(destination.app)) throw new Error("Invalid app name");
      path = navigation[destination.kind].path.replace(":app", destination.app);
      break;
  }
  return org ? `/o/${encodeURIComponent(org)}${orgRelativePath(path)}` : path;
}
