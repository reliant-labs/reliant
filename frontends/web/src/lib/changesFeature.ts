/**
 * Whether the forge console lists "Feature flags & experiments" (Forge
 * Changes: on/off, percentage rollouts and A/B tests) in its nav.
 *
 * OFF BY DEFAULT, from the deployment's web config (`CHANGES_UI = "true"`,
 * web_config.proto): it says whether this deployment's control plane serves
 * ChangesService. A deployment on an older control plane, or none, leaves it
 * unset, so no nav row opens onto "not available". The route itself stays
 * mounted: a URL still opens and says so.
 */
import { loadConfig } from "@/lib/config_gen";

export function changesUIEnabled(): boolean {
  return loadConfig().CHANGES_UI === "true";
}
