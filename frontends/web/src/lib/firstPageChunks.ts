/**
 * Asks for the first page's own chunks as soon as the entry runs. The router
 * asks for them only once the route tree (its own chunk) is in, one round trip
 * and one large download later.
 *
 * Only for someone with a stored session: a signed-out visitor is on the way
 * to the sign-in page. Only the pages people start on; any other path loads as
 * it did. The importers name the same modules routes.tsx does, so nothing is
 * fetched twice.
 */
import { orgFreePath } from "./paths/org";
import { shouldRedirectToMobileNow } from "./mobileRedirect";

/** supabase.ts's STORAGE_KEY: a localStorage key, or a cookie's name before its `.0`. */
const SESSION_KEY = "supabase-auth";

function hasStoredSession(): boolean {
  try {
    return localStorage.getItem(SESSION_KEY) !== null || document.cookie.includes(`${SESSION_KEY}.`);
  } catch {
    return false;
  }
}

type Importer = () => Promise<unknown>;

const HOME: Importer[] = [() => import("../App")];
const INBOX: Importer[] = [() => import("../components/inbox/InboxPage")];
const PROJECTS: Importer[] = [() => import("../components/Projects/ProjectsPage")];
const PHONE: Importer[] = [
  () => import("../components/Mobile/MobileShell"),
  () => import("../components/Mobile/MobileSplitLayout"),
];
const PHONE_CHAT: Importer[] = [...PHONE, () => import("../components/Mobile/MobileChatScreen")];

/** The chunks of the page `pathname` opens on, or none for a page not listed here. */
export function firstPageImporters(pathname: string, phone: boolean): Importer[] {
  const path = orgFreePath(pathname);
  if (phone || path === "/m" || path.startsWith("/m/")) return /^\/m\/chats\/./.test(path) ? PHONE_CHAT : PHONE;
  if (path === "/" || path.startsWith("/project/")) return HOME;
  if (path === "/inbox") return INBOX;
  if (path === "/projects") return PROJECTS;
  return [];
}

export function startFirstPageChunks(): void {
  if (!hasStoredSession()) return;
  const { pathname, search } = window.location;
  const phone = shouldRedirectToMobileNow({ pathname: orgFreePath(pathname), search });
  // The router imports the same module and handles a chunk that cannot load.
  for (const load of firstPageImporters(pathname, phone)) load().catch(() => {});
}
