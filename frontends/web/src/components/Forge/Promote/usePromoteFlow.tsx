// Copyright (c) 2025 Reliant Labs

/**
 * The promote flow every console page shares: the request the reader made,
 * and the plan dialog that carries it out (PromoteDialog). A rollback is a
 * promotion to an older release, so "Roll back prod to v1.4" on the Overview,
 * on a workload or on a release all land here, and all go through the same
 * plan and confirmation — never a direct write.
 *
 * The plan needs a daemon on the project's checkout, so a console opened on a
 * project no Reliant project here declares can read but not promote, and the
 * control says why.
 */

import { useMemo, useState, type ReactNode } from "react";

import { ownerOf, useAppSet } from "@/hooks/appSet";
import { useProject } from "@/hooks/project-queries";
import { isForgeShell } from "@/lib/shell";

import { useForgeConsole } from "../Console/consoleContext";
import type { PromoteControl, PromoteRequest } from "../Releases/ReleasesList";
import { shortVersion } from "../Releases/releaseModel";
import { PromoteDialog } from "./PromoteDialog";
import { useObsReadOnly } from "../Observability/obsReadOnly";

export function usePromoteFlow(): { control: PromoteControl; dialog: ReactNode } {
  const { projectId: ownProjectId, apps } = useForgeConsole();
  const [shown, setRequest] = useState<PromoteRequest | null>(null);
  // Over a set of apps (hooks/appSet.tsx) a request is one member's: the app it names, else the
  // release's (`blog/v1.4` is blog's v1.4), promoted as that member knows it.
  const appSet = useAppSet();
  const request = useMemo(() => {
    if (!shown || !appSet) return shown;
    const owner = ownerOf(appSet, "versions", shown.version);
    return { ...shown, version: owner.name, app: shown.app ?? owner.app };
  }, [shown, appSet]);
  const member = request?.app ? apps?.find((candidate) => candidate.app === request.app) : undefined;
  const set = (apps?.length ?? 0) > 1;
  const projectId = member ? member.projectId : set ? null : ownProjectId;
  const projectName = useProject(projectId)?.name;
  const lock = useObsReadOnly();
  const control = useMemo<PromoteControl>(
    () => ({
      onPromote: setRequest,
      blockedReason: lock.readOnly
        ? (lock.reason ?? "Read-only")
        : set ? null
        : ownProjectId
        ? null
        : isForgeShell()
          ? "Promotions are planned against a checkout of this project: run `forge env promote --to <env>` there."
          : "Promoting plans the change against this project's checkout. Open the project in Reliant, with its daemon running, to promote from here.",
    }),
    [ownProjectId, set, lock.readOnly, lock.reason]
  );
  const dialog =
    request && projectId ? (
      <PromoteDialog
        isOpen
        onClose={() => setRequest(null)}
        projectId={projectId}
        env={request.env}
        release={request.version}
        projectName={projectName}
        title={
          request.intent === "rollback"
            ? `Roll back ${request.env} to ${shortVersion(request.version)}`
            : `Promote ${shortVersion(request.version)} to ${request.env}`
        }
      />
    ) : null;
  return { control, dialog };
}
