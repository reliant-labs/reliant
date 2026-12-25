// Copyright (c) 2026 Reliant Labs

/** What the blended Security pages share (VulnerabilitiesBlendedPage, SbomsBlendedPage). */

import type { BlendedApp } from "../Console/blend";
import { ENV_ALL } from "../Console/envScope";
import type { SeveralApp } from "../Console/severalProjects";

/**
 * The app's control-plane environment id under the page's environment: the
 * chosen one's (strict: an app without it is never shown, useBlendScope), none
 * under All, where every environment is read.
 */
export function environmentIdOf(app: SeveralApp, env: string): string | undefined {
  if (env === ENV_ALL) return undefined;
  return (app as BlendedApp).envs?.find((candidate) => candidate.name === env)?.id;
}
