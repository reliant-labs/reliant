/**
 * Whether the console lists Admin actions: the nav row and the link on an
 * environment's page.
 *
 * OFF BY DEFAULT, from the deployment's web config (`ADMIN_ACTIONS_UI = "true"`,
 * web_config.proto). The pages talk to the control plane's
 * AdminActionsService, whose handlers are not served yet; a nav row that
 * opened onto "not available" would be a promise the product cannot keep. The
 * routes stay mounted, so a link still opens and says what it needs, and
 * turning this on is the only step once the control plane ships.
 *
 * Read at call time, never at module scope: tests set the document per case.
 */
import { loadConfig } from "@/lib/config_gen";

export function adminActionsUIEnabled(): boolean {
  try {
    return loadConfig().ADMIN_ACTIONS_UI === "true";
  } catch {
    return false;
  }
}
