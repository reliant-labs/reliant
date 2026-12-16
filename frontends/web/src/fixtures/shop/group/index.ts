// Copyright (c) 2026 Reliant Labs

/** Every section's group-world story (one module per console section), in nav order. */

import type { FixturePack } from "../../transport";

import * as analytics from "./analytics";
import * as auth from "./auth";
import * as configure from "./configure";
import * as dashboards from "./dashboards";
import * as data from "./data";
import * as deployments from "./deployments";
import * as experiments from "./experiments";
import * as ml from "./ml";
import * as observability from "./observability";
import * as overview from "./overview";
import * as security from "./security";
import * as storage from "./storage";
import * as tests from "./tests";

export function groupSectionOverlays(opts: { split: boolean }): FixturePack[] {
  return [overview, deployments, configure, observability, dashboards, analytics, tests, security, experiments, data, storage, auth, ml].flatMap((section) => section.overlays(opts));
}
