// Copyright (c) 2026 Reliant Labs

/**
 * The Overview of several projects (dev-docs/design/group-console.md): the
 * blended Overview (Workloads/blend/BlendedOverview.tsx), every app in scope
 * at once in the one-app Overview's layout. It is the console's Overview
 * while the shell shows several projects (aggregate/registry.ts) and the Home
 * at the top of the Projects page (ProjectsOverview).
 */

import type { ReactNode } from "react";

import { GroupEditActions } from "../../Layout/scope/GroupEditActions";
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
  // The scope as it is: outside the console a folder of one deployed app is still the folder.
  const several = useShellSeveralApps();
  if (!several) return null;
  // Its rows open their app alone, as in the console (aggregate/AggregateHost.tsx).
  return (
    <OneAppLinks>
      <BlendedOverviewPage
        page={OVERVIEW_PAGE}
        apps={several.apps}
        mode={several.mode}
        headerNavigation={header.headerNavigation}
        // A folder on screen has its Share and Edit folder here, as the console's page bar does.
        headerActions={
          <>
            <GroupEditActions shareOnPhone />
            {header.headerActions}
          </>
        }
      />
    </OneAppLinks>
  );
}

/** The registry's name for the Overview across several projects: the blended Overview. */
export const ProjectsOverviewPage = BlendedOverviewPage;
