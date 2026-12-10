/**
 * Whether the console shows Runbooks: the Observability › Runbooks nav row
 * and the Runbooks panel on an issue and an alert.
 *
 * OFF BY DEFAULT, from the deployment's web config (`RUNBOOKS_UI = "true"`,
 * web_config.proto). The pages talk to the control plane's RunbooksService,
 * which is not served everywhere yet; a nav row that opened onto "not
 * available" would be a promise the product cannot keep. The routes stay
 * mounted, so an alert's runbook_url still opens and says so, and turning
 * this on is the only step once the control plane ships.
 *
 * Read at call time, never at module scope: tests set the document per case.
 */
import { loadConfig } from "@/lib/config_gen";

export function runbooksUIEnabled(): boolean {
  try {
    return loadConfig().RUNBOOKS_UI === "true";
  } catch {
    return false;
  }
}
