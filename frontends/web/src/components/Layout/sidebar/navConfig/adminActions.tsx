// Copyright (c) 2026 Reliant Labs

/**
 * Admin actions: run the app's own declared admin rpcs on an environment
 * (components/Forge/Actions), the last row of Data ▾, after Databases,
 * Storage and Auth, the other pages that operate on what an environment holds.
 *
 * Listed behind the web config's ADMIN_ACTIONS_UI (lib/adminActionsFeature.ts)
 * until the control plane serves AdminActionsService, and always while one of
 * its pages is open. Its own file so the Actions work and the shell's
 * items.tsx barely touch; items.tsx's dataGroup places it.
 */

import { SquareTerminal } from "lucide-react";

import { withSearch } from "@/lib/paths";
import { adminActionsUIEnabled } from "@/lib/adminActionsFeature";

import { consolePath } from "../../../Forge/Console/paths";
import type { NavCtx, NavRow } from "./types";

const onAdminActionsPage = (ctx: NavCtx) => ctx.page?.kind === "admin-actions" || ctx.page?.kind === "admin-action";

export const adminActions: NavRow = {
  kind: "row",
  id: "admin-actions",
  label: "Admin actions",
  icon: <SquareTerminal className="size-4" aria-hidden="true" />,
  href: (ctx) => (ctx.app ? withSearch(consolePath(ctx.app, { kind: "admin-actions" }), { env: ctx.console?.env }) : undefined),
  match: onAdminActionsPage,
  page: "admin-actions",
  available: (ctx) => !!ctx.app && (adminActionsUIEnabled() || onAdminActionsPage(ctx)),
};
