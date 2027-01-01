// Copyright (c) 2026 Reliant Labs

/**
 * What Now, Board and List have in common: the title, the switch between them
 * (Now first), the filter and New task. A project in the shell's scope is
 * filled in on a new task.
 */

import { Plus, Settings2 } from "lucide-react";
import type { ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import { tasksBoardPath, tasksListPath, tasksPath, tasksSettingsPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { NewTaskDialog } from "../Task/NewTaskDialog";
import { useTaskFilter, withFilter } from "./filter";
import { FilterButton } from "./FilterButton";
import type { Who } from "./people";
import { useWorkScope } from "./scope";
import { useWorkSearch } from "./search";
import { FOCUS_RING } from "./ui";

export type TasksView = "now" | "board" | "list";

const VIEWS: { id: TasksView; label: string; path: () => string }[] = [
  { id: "now", label: "Now", path: () => tasksPath() },
  { id: "board", label: "Board", path: () => tasksBoardPath() },
  { id: "list", label: "List", path: () => tasksListPath() },
];

function ViewSwitch({ view }: { view: TasksView }) {
  const { filter } = useTaskFilter();
  return (
    <nav aria-label="Task views" className="flex gap-0.5 rounded-lg border border-border p-0.5">
      {VIEWS.map((option) => (
        <Link
          key={option.id}
          href={withFilter(option.path(), filter)}
          aria-current={option.id === view ? "page" : undefined}
          className={cn("rounded-md px-3 py-1 text-ui", FOCUS_RING, option.id === view ? "bg-foreground/10 font-medium text-foreground" : "text-muted-foreground hover:text-foreground")}
        >
          {option.label}
        </Link>
      ))}
    </nav>
  );
}

export function TasksFrame({ view, orgId, who, children }: { view: TasksView; orgId: string; who: Who; children: ReactNode }) {
  const { flag, set } = useWorkSearch();
  const scope = useWorkScope();
  return (
    <>
      <header className="flex flex-wrap items-center gap-2">
        <h1 className="mr-auto text-title text-foreground">Tasks</h1>
        {/* On a phone New task stays beside the title and these take the next line. */}
        <div className="flex items-center gap-2 max-sm:order-last max-sm:basis-full">
          <ViewSwitch view={view} />
          <FilterButton orgId={orgId} who={who} />
          <Link
            href={tasksSettingsPath()}
            aria-label="Lanes and tags"
            title="Lanes and tags"
            className={cn("flex size-9 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/5 hover:text-foreground", FOCUS_RING)}
          >
            <Settings2 className="size-4" aria-hidden="true" />
          </Link>
        </div>
        <Button leftIcon={<Plus />} onClick={() => set({ new: true })}>
          New task
        </Button>
      </header>
      {children}
      {flag("new") && (
        <NewTaskDialog who={who} projectIds={scope.projectIds.length === 1 ? scope.projectIds : undefined} onClose={() => set({ new: undefined }, { replace: true })} />
      )}
    </>
  );
}
