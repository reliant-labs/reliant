// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Members › Shared, the person's own half: every project of theirs
 * in the org with its Share button, and how to stop sharing a chat. Offered to
 * every member, since sharing what you own needs no role.
 *
 * Their shared chats are not listed: no read returns them. ListChats has no
 * visibility filter and leaves out archived chats and runs, so a list built
 * from it would miss shares.
 */

import type { ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import { cn } from "@/lib/utils";
import type { MyOrg } from "@/services/controlPlane/orgs";
import type { Project } from "@/store/projectStore";

import { useOwnOrgProjects } from "../../../Sharing/ownProjects";
import { projectShareStateLabel, useShareProjectDialog } from "../../../Sharing/ProjectShareState";

export function YourSharing({ org }: { org: MyOrg }) {
  const own = useOwnOrgProjects(org.id);
  const share = useShareProjectDialog();
  const orgName = org.name;

  return (
    <>
      <Section id="your-projects" title="Your projects" note={`Members of ${orgName} see a shared project read-only. Sharing one shares none of its chats.`}>
        {own.isLoading ? (
          <Line role="status">Loading…</Line>
        ) : own.error && own.projects.length === 0 ? (
          <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-3" role="alert">
            <span className="text-ui text-muted-foreground">Could not load your projects.</span>
            <Button variant="outline" size="sm" onClick={own.refetch}>
              Try again
            </Button>
          </div>
        ) : own.projects.length === 0 ? (
          <Line testId="your-projects-empty">You have no projects in {orgName} yet.</Line>
        ) : (
          <ul className="divide-y divide-border-subtle">
            {own.projects.map((project) => (
              <ProjectRow key={project.id} project={project} orgName={orgName} onShare={share.openShare} />
            ))}
          </ul>
        )}
      </Section>

      <Section id="your-chats" title="Your shared chats">
        <Line testId="your-chats-how">
          Shared chats can’t be listed here yet. To stop sharing one, open the chat, then choose Stop sharing… from the menu at its top.
        </Line>
      </Section>
      {share.dialog}
    </>
  );
}

function ProjectRow({ project, orgName, onShare }: { project: Project; orgName: string; onShare: (project: Project) => void }) {
  const shared = project.visibility === "org";
  return (
    <li className="flex flex-wrap items-center gap-3 px-4 py-3" data-testid={`your-project-row-${project.id}`}>
      <div className="min-w-0 flex-1">
        <p className="truncate text-ui font-medium text-foreground">{project.name}</p>
        <p className={cn("text-meta", shared ? "text-foreground" : "text-muted-foreground")}>{projectShareStateLabel(project, orgName)}</p>
      </div>
      <Button
        variant="outline"
        size="sm"
        onClick={() => onShare(project)}
        aria-label={`Share ${project.name}`}
        data-testid={`your-project-share-${project.id}`}
      >
        Share
      </Button>
    </li>
  );
}

function Section({ id, title, note, children }: { id: string; title: string; note?: string; children: ReactNode }) {
  return (
    <section className="rounded-xl border border-border bg-card" aria-labelledby={`${id}-heading`} data-testid={id}>
      <div className="border-b border-border px-4 py-3">
        <h3 id={`${id}-heading`} className="text-ui font-semibold text-foreground">
          {title}
        </h3>
        {note && <p className="text-meta text-muted-foreground">{note}</p>}
      </div>
      {children}
    </section>
  );
}

function Line({ children, testId, role }: { children: ReactNode; testId?: string; role?: "status" }) {
  return (
    <p className="px-4 py-3 text-ui text-muted-foreground" data-testid={testId} role={role}>
      {children}
    </p>
  );
}
