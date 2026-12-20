// Copyright (c) 2025 Reliant Labs

/**
 * "Run investigation": start the built-in Autopilot investigation
 * (builtin://autopilot-investigate-issue) on the issue or alert on screen,
 * by hand. It is the same workflow an automation on the issue.* and
 * alert.firing platform events runs, started by the person who pressed the
 * button: their run, on their machine, and its "draft a fix?" question
 * comes to them.
 *
 * It opens Run… (RunNowDialog) with the inputs filled from what the view
 * knows — the event, the forge project, the environment and the issue or
 * alert id, references only (askReliantPrompt.ts's rule: the workflow reads
 * the rest itself with `reliant forge obs`) — so the person picks the
 * machine and presses Start. Which Reliant project the run belongs to is
 * decided as Ask Reliant decides it (askReliantProject.ts): the one that
 * declares the console's forge project, else the current one.
 *
 * Where no run can start (handoff mode: the forge shell, a demo), it is not
 * offered; "Ask an agent" is.
 */

import { useContext, useState } from "react";
import { Microscope } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { RunNowDialog } from "@/components/workflow/run/RunNowDialog";
import { fetchProjects } from "@/hooks/project-queries";
import { toast } from "@/lib/toast-manager";
import { useProjectStore } from "@/store/projectStore";

import { ForgeConsoleContext } from "../../Console/consoleContextValue";
import { useAskAgentMode } from "./askAgentMode";
import { useObsAskContext } from "./askReliantContext";
import { resolveAskProject } from "./askReliantProject";

/** The workflow Run investigation starts. */
export const INVESTIGATE_WORKFLOW = "builtin://autopilot-investigate-issue";

/** What an investigation is about: an issue's transition, or a firing alert. */
export type InvestigationTarget =
  | { kind: "issue"; issueId: string; env: string | null; event: "issue.new" | "issue.regressed" | "issue.spiking"; release?: string }
  | { kind: "alert"; alertId: string; rule: string; env: string | null; release?: string };

/** The workflow's inputs for target in forgeProject: ids and names only. */
export function investigationInputs(target: InvestigationTarget, forgeProject: string): Record<string, unknown> {
  const common: Record<string, unknown> = { event_project: forgeProject, env: target.env ?? "" };
  if (target.release) common.release = target.release;
  if (target.kind === "issue") return { ...common, event: target.event, issue_id: target.issueId };
  return { ...common, event: "alert.firing", alert_id: target.alertId };
}

/** The run's opening message: what it is about, in the words the trigger's prompt uses. */
export function investigationMessage(target: InvestigationTarget, forgeProject: string): string {
  const where = `${target.env ? `${target.env} of ` : ""}${forgeProject}`;
  return target.kind === "issue"
    ? `Investigate ${target.event} ${target.issueId} in ${where}.`
    : `Investigate alert ${target.rule} (${target.alertId}) in ${where}.`;
}

const HINT = "Run the Autopilot investigation on this: it reads the issue, its trace, release and blast radius, and writes a report with the suspected cause and a proposed fix.";

export function RunInvestigation({ target, forgeProject: forgeProjectProp, testId }: { target: InvestigationTarget; forgeProject?: string; testId?: string }) {
  const consoleContext = useContext(ForgeConsoleContext);
  const obs = useObsAskContext();
  const { mode } = useAskAgentMode();
  const [resolving, setResolving] = useState(false);
  const [projectId, setProjectId] = useState<string | null>(null);
  const forgeProject = (forgeProjectProp ?? consoleContext?.forgeProject ?? obs.forgeProject ?? "").trim();

  if (mode === "handoff" || !forgeProject) return null;

  const open = async () => {
    setResolving(true);
    try {
      const projects = await fetchProjects().catch(() => []);
      const { currentProject } = useProjectStore.getState();
      const resolution = resolveAskProject({
        forgeProject,
        consoleProjectId: forgeProject === consoleContext?.forgeProject ? consoleContext?.projectId : undefined,
        projects,
        currentProject,
      });
      const chosen = resolution.kind === "project" ? resolution.project.id : resolution.preselected;
      if (!chosen) {
        toast.warning(`No Reliant project holds ${forgeProject}'s checkout yet. Add the project, then run the investigation from it.`);
        return;
      }
      setProjectId(chosen);
    } finally {
      setResolving(false);
    }
  };

  const id = target.kind === "issue" ? target.issueId : target.alertId;
  return (
    <>
      <Button
        variant="outline"
        size="sm"
        leftIcon={<Microscope className="h-3.5 w-3.5" />}
        onClick={() => void open()}
        loading={resolving}
        disabled={resolving}
        title={HINT}
        data-testid={testId ?? `run-investigation-${id}`}
      >
        Run investigation
      </Button>
      <RunNowDialog
        open={projectId !== null}
        onClose={() => setProjectId(null)}
        projectId={projectId ?? ""}
        workflowRef={INVESTIGATE_WORKFLOW}
        initialParams={investigationInputs(target, forgeProject)}
        initialMessage={investigationMessage(target, forgeProject)}
      />
    </>
  );
}
