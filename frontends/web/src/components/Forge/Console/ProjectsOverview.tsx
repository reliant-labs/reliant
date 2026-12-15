// Copyright (c) 2026 Reliant Labs

/**
 * The Overview of several projects (dev-docs/design/group-console.md): the
 * blended Overview (Workloads/blend/BlendedOverview.tsx), every app in scope
 * at once in the one-app Overview's layout. It is the console's Overview
 * while the shell shows several projects (aggregate/registry.ts) and the Home
 * at the top of the Projects page (ProjectsOverview).
 */

import type { ReactNode } from "react";

import { BlendedOverviewPage } from "../Workloads/blend/BlendedOverview";
import { useSeveralApps } from "./severalProjects";

const OVERVIEW_PAGE = { kind: "overview" } as const;

interface OverviewHeaderProps {
  headerActions?: ReactNode;
  headerNavigation?: ReactNode;
}

/** The Overview of the projects the shell shows, outside the console (the Projects page's Home). */
export function ProjectsOverview(header: OverviewHeaderProps) {
  const several = useSeveralApps();
  if (!several) return null;
  return <BlendedOverviewPage page={OVERVIEW_PAGE} apps={several.apps} mode={several.mode} {...header} />;
}

/** The registry's name for the Overview across several projects: the blended Overview. */
export const ProjectsOverviewPage = BlendedOverviewPage;
