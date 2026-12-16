// Copyright (c) 2025 Reliant Labs

/**
 * The console context's value and object (consoleContext.ts explains what it
 * holds). Its own module so components outside the console's pages (the
 * project shell's empty states, EmptyState/ProjectEmptyCta.tsx) can read it
 * when present without pulling in, or being broken by a mock of, the hooks.
 */

import { createContext } from "react";

import type { AppSetMember } from "@/hooks/appSet";
import type { useForgeRoster } from "@/hooks/forge-queries";

import type { ConsolePage } from "./paths";

export interface ForgeConsole {
  forgeProject: string;
  projectId: string | null;
  page: ConsolePage;
  env: string;
  setEnv: (env: string) => void;
  /** The project's environments — the same roster the nav and scope control read. Over a set of apps, the merged one (hooks/appSet.tsx). */
  roster: ReturnType<typeof useForgeRoster>;
  /**
   * A console page's href, carrying the scope. `app`: the app the page is of,
   * when it is not the console's own — an object of one member of a set (its
   * service, workload, release) opens in that member's console.
   */
  href: (page: ConsolePage, search?: Record<string, unknown>, app?: string) => string;
  /**
   * The apps the console shows (hooks/appSet.tsx): the set's members while the
   * shell shows several, else the console's app alone. Optional only so a
   * hand-built context (a test, a preview) need not name it.
   */
  apps?: readonly AppSetMember[];
}

export const ForgeConsoleContext = createContext<ForgeConsole | null>(null);
