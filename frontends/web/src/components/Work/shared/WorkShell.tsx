// Copyright (c) 2026 Reliant Labs

/**
 * Every Tasks page's frame: the gate, the area chrome, and the org the page
 * reads in.
 *
 * The page asks the gate again (useWorkAccess) rather than trusting the nav: a
 * typed or bookmarked /tasks URL reaches here with no nav in between. While
 * the answer loads nothing is drawn, and a no, an error or a tab with no org
 * gets what any unknown route gets (the home), as GTM's pages do.
 *
 * The page is keyed by the org, so nothing typed or open in one org is still
 * there in another.
 */

import { Navigate } from "@tanstack/react-router";
import { createContext, useContext, type ReactNode } from "react";

import { goalsPath, homePath, tasksPath } from "@/lib/paths";

import { AreaShell } from "../../Layout/AreaShell";
import { useWorkAccess } from "./access";
import { WorkNotices } from "./notice";

const WorkOrgContext = createContext<string | null>(null);

/** The org a Tasks subtree reads in: WorkShell's, or a test's. */
export const WorkOrgProvider = WorkOrgContext.Provider;

export function useWorkOrgId(): string {
  const orgId = useContext(WorkOrgContext);
  if (!orgId) throw new Error("useWorkOrgId: outside WorkShell");
  return orgId;
}

/** The app's not-found page, exactly as routes.tsx's root `notFoundComponent` draws it. */
export function WorkNotFound() {
  return <Navigate to={homePath()} search={{}} />;
}

export function WorkShell({
  area = "tasks",
  path,
  width = "wide",
  children,
  testId,
}: {
  area?: "tasks" | "goals";
  /** A view of the area with its own URL (Board, List): not a detail page of it. */
  path?: string;
  /** `full`: the board and the list use the whole window. */
  width?: "wide" | "full";
  children: ReactNode;
  testId: string;
}) {
  const access = useWorkAccess();
  if (access.loading) return null;
  if (!access.enabled || !access.orgId) return <WorkNotFound />;
  return (
    <WorkOrgProvider value={access.orgId}>
      <AreaShell areaPath={path ?? (area === "goals" ? goalsPath() : tasksPath())} areaLabel={area === "goals" ? "Goals" : "Tasks"} areaNoun={area} wide={width === "wide"} full={width === "full"}>
        <div key={access.orgId} className="forge-ui space-y-6" data-testid={testId}>
          <WorkNotices>{children}</WorkNotices>
        </div>
      </AreaShell>
    </WorkOrgProvider>
  );
}
