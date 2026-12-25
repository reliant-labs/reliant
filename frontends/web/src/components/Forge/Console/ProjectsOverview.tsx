// Copyright (c) 2026 Reliant Labs

/**
 * The Overview of several projects (dev-docs/design/group-console.md): the
 * blended Overview (Workloads/blend/BlendedOverview.tsx), every app in scope
 * at once in the one-app Overview's layout. It is the console's Overview
 * while the shell shows several projects (aggregate/registry.ts) and the Home
 * at the top of the Projects page (ProjectsOverview).
 */

import type { ReactNode } from "react";

import { GroupNotShared } from "../../Layout/scope/GroupNotShared";
import { useShellLensNotShared } from "../../Layout/sidebar/shellProject";
import { BlendedOverviewPage } from "../Workloads/blend/BlendedOverview";
import { OneAppLinks } from "./blend/oneApp";
import { useShellSeveralApps } from "./severalProjects";

const OVERVIEW_PAGE = { kind: "overview" } as const;

interface OverviewHeaderProps {
  headerActions?: ReactNode;
  headerNavigation?: ReactNode;
}

/** The Overview of the projects the shell shows, outside the console (the Projects page's Home). */
export function ProjectsOverview(header: OverviewHeaderProps) {
  // The scope as it is: outside the console a group of one deployed app is still the group.
  const several = useShellSeveralApps();
  // An org group whose projects are all private to other people: say so, not an empty Overview.
  const notShared = useShellLensNotShared();
  if (notShared) return <GroupNotShared name={notShared.name} navigation={header.headerNavigation} />;
  if (!several) return null;
  // Its rows open their app alone, as in the console (aggregate/AggregateHost.tsx).
  return (
    <OneAppLinks>
      <BlendedOverviewPage page={OVERVIEW_PAGE} apps={several.apps} mode={several.mode} {...header} />
    </OneAppLinks>
  );
}

/** The registry's name for the Overview across several projects: the blended Overview. */
export const ProjectsOverviewPage = BlendedOverviewPage;
