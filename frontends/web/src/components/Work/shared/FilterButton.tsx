// Copyright (c) 2026 Reliant Labs

/** The Filter control of Now, Board and List: goal, tag, assignee and project. */

import { ChevronDown, ListFilter } from "lucide-react";
import { useMemo } from "react";

import Button from "@/components/forge-ui/button";
import Combobox, { type ComboboxOption } from "@/components/forge-ui/combobox";
import Popover from "@/components/forge-ui/popover";
import { useProjects } from "@/hooks/project-queries";

import { UNASSIGNED, useTaskFilter } from "./filter";
import { tagPath } from "./model";
import type { Who } from "./people";
import { assigneeOptions } from "./pickers";
import { useGoals, useTags } from "./queries";
import { useWorkScope } from "./scope";
import { Field } from "./ui";

const ANY = "any";

function Choice({ label, any, value, options, onChange }: { label: string; any: string; value: string; options: ComboboxOption[]; onChange: (value: string) => void }) {
  const all = [{ value: ANY, label: any }, ...options];
  const current = all.find((option) => option.value === (value || ANY))?.label ?? any;
  return (
    <Field label={label}>
      <Combobox
        aria-label={label}
        options={all}
        value={value || ANY}
        onChange={(next) => next !== null && onChange(next === ANY ? "" : next)}
        panelClassName="forge-ui"
        searchPlaceholder={`Find a ${label.toLowerCase()}`}
        trigger={({ selected: _selected, open: _open, ...props }) => (
          <button
            {...props}
            type="button"
            aria-label={`${label}: ${current}`}
            className="inline-flex min-h-9 w-full items-center justify-between gap-2 rounded-md border border-border bg-background px-3 py-1.5 text-left text-ui text-foreground hover:border-foreground/30 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <span className="min-w-0 truncate">{current}</span>
            <ChevronDown className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          </button>
        )}
      />
    </Field>
  );
}

export function FilterButton({ orgId, who }: { orgId: string; who: Who }) {
  const { filter, count, change, clear } = useTaskFilter();
  const { goals, byId: goalsById } = useGoals(orgId);
  const { byId: tags } = useTags(orgId);
  const { projects } = useProjects();
  const scope = useWorkScope();
  const goalOptions = useMemo(
    () => goals.filter((goal) => !goal.closedAt || goal.id === filter.goalId).map((goal) => ({ value: goal.id, label: goal.title, description: goalsById.get(goal.parentGoalId)?.title })),
    [goals, goalsById, filter.goalId],
  );
  const tagOptions = useMemo(() => [...tags.keys()].map((id) => ({ value: id, label: tagPath(tags, id) })).sort((a, b) => a.label.localeCompare(b.label)), [tags]);
  const projectOptions = projects.filter((project) => !scope.narrowed || scope.projectIds.includes(project.id)).map((project) => ({ value: project.id, label: project.name }));

  return (
    <Popover
      align="right"
      label="Filter tasks"
      panelClassName="forge-ui w-72 space-y-3 p-3"
      trigger={(props) => (
        <Button {...props} variant="outline" leftIcon={<ListFilter />}>
          Filter{count ? ` (${count})` : ""}
        </Button>
      )}
    >
      <Choice label="Goal" any="Any goal" value={filter.goalId} options={goalOptions} onChange={(goalId) => change({ goalId })} />
      <Choice label="Tag" any="Any tag" value={filter.tagId} options={tagOptions} onChange={(tagId) => change({ tagId })} />
      <Choice label="Assignee" any="Anyone" value={filter.assignee} options={[{ value: UNASSIGNED, label: "Nobody" }, ...assigneeOptions(who)]} onChange={(assignee) => change({ assignee })} />
      {projectOptions.length > 1 && (
        <Choice label="Project" any={scope.narrowed ? "All shown" : "Any project"} value={filter.projectId} options={projectOptions} onChange={(projectId) => change({ projectId })} />
      )}
      {count > 0 && (
        <Button variant="ghost" size="sm" onClick={clear}>
          Clear
        </Button>
      )}
    </Popover>
  );
}
