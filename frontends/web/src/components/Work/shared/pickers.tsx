// Copyright (c) 2026 Reliant Labs

/**
 * The pickers for what a task or goal carries: lane, priority, assignee, goal,
 * tags, projects, person. The same control on a task page, in a new-task
 * dialog and in a filter; its button reads as the value it holds.
 */

import { ChevronDown, Lock, Target } from "lucide-react";
import { useMemo, type ReactNode } from "react";

import Combobox, { type ComboboxOption, type ComboboxTriggerProps } from "@/components/forge-ui/combobox";
import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import type { PopoverTriggerProps } from "@/components/forge-ui/popover";
import { WorkAssigneeKind, WorkPriority, type WorkGoal, type WorkLane, type WorkTag } from "@/gen/reliant/v1/work_pb";
import { cn } from "@/lib/utils";

import { AgentAvatar, LaneIcon, PersonAvatar, PriorityIcon } from "./icons";
import { PRIORITIES, priorityLabel, tagPath } from "./model";
import type { Who } from "./people";

/** `value`: reads as the attribute's value. `field`: reads as a form field. */
export type PickerLook = "value" | "field";

const LOOKS: Record<PickerLook, string> = {
  value: "-mx-1.5 min-h-7 max-w-full gap-2 rounded-md px-1.5 py-0.5 text-left hover:bg-foreground/5 disabled:hover:bg-transparent",
  field: "min-h-9 w-full justify-between gap-2 rounded-md border border-border bg-background px-3 py-1.5 text-left hover:border-foreground/30",
};

interface TriggerOptions {
  label: string;
  look: PickerLook;
  children: ReactNode;
  /** The value is several chips, which may wrap; one value keeps its icon beside its words. */
  many?: boolean;
}

function triggerButton({ label, look, children, many }: TriggerOptions, props: PopoverTriggerProps & { disabled?: boolean }) {
  return (
    <button
      {...props}
      type="button"
      aria-label={label}
      className={cn("inline-flex items-center text-ui text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-default", LOOKS[look])}
    >
      <span className={cn("flex min-w-0 items-center gap-2", many && "flex-wrap")}>{children}</span>
      {look === "field" && <ChevronDown className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />}
    </button>
  );
}

/** A Combobox trigger: its own `selected` and `open` never reach the DOM. */
const comboTrigger =
  (options: TriggerOptions) =>
  ({ selected: _selected, open: _open, ...props }: ComboboxTriggerProps) =>
    triggerButton(options, props);

const unset = (text: string) => <span className="text-muted-foreground">{text}</span>;

interface Common {
  look?: PickerLook;
  disabled?: boolean;
}

export function LanePicker({ lanes, value, onChange, look = "value", disabled }: Common & { lanes: readonly WorkLane[]; value: string; onChange: (laneId: string) => void }) {
  const lane = lanes.find((candidate) => candidate.id === value);
  return (
    <DropdownMenu
      align="left"
      menuClassName="forge-ui max-h-80 overflow-y-auto"
      disabled={disabled}
      groups={[
        {
          selection: "single",
          items: lanes.map((candidate) => ({
            label: candidate.name,
            icon: <LaneIcon category={candidate.category} />,
            checked: candidate.id === value,
            onClick: () => candidate.id !== value && onChange(candidate.id),
          })),
        },
      ]}
      trigger={(props) =>
        triggerButton(
          {
            label: `Lane: ${lane?.name ?? "none"}`,
            look,
            children: lane ? (
              <>
                <LaneIcon category={lane.category} />
                <span className="truncate">{lane.name}</span>
              </>
            ) : (
              unset("Lane")
            ),
          },
          { ...props, disabled },
        )
      }
    />
  );
}

export function PriorityPicker({ value, onChange, look = "value", disabled }: Common & { value: WorkPriority; onChange: (priority: WorkPriority) => void }) {
  const current = value || WorkPriority.NONE;
  return (
    <DropdownMenu
      align="left"
      menuClassName="forge-ui max-h-80 overflow-y-auto"
      disabled={disabled}
      groups={[
        {
          selection: "single",
          items: PRIORITIES.map((priority) => ({
            label: priorityLabel(priority),
            icon: <PriorityIcon priority={priority} decorative />,
            checked: priority === current,
            onClick: () => priority !== current && onChange(priority),
          })),
        },
      ]}
      trigger={(props) =>
        triggerButton(
          {
            label: `Priority: ${priorityLabel(current)}`,
            look,
            children:
              current === WorkPriority.NONE ? (
                unset("No priority")
              ) : (
                <>
                  <PriorityIcon priority={current} decorative />
                  {priorityLabel(current)}
                </>
              ),
          },
          { ...props, disabled },
        )
      }
    />
  );
}

export interface AssigneeValue {
  kind: WorkAssigneeKind;
  id: string;
}

const NOBODY = "none";

export const assigneeKey = (assignee: AssigneeValue | undefined) =>
  assignee?.kind === WorkAssigneeKind.PERSON ? `person:${assignee.id}` : assignee?.kind === WorkAssigneeKind.AGENT ? `agent:${assignee.id}` : NOBODY;

export function assigneeFromKey(key: string): AssigneeValue {
  const cut = key.indexOf(":");
  const kind = key.slice(0, cut);
  if (kind === "person") return { kind: WorkAssigneeKind.PERSON, id: key.slice(cut + 1) };
  if (kind === "agent") return { kind: WorkAssigneeKind.AGENT, id: key.slice(cut + 1) };
  return { kind: WorkAssigneeKind.UNSPECIFIED, id: "" };
}

export function assigneeOptions(who: Who): ComboboxOption[] {
  return [
    ...who.people.map((person) => ({ value: `person:${person.id}`, label: person.id === who.selfId ? `${person.name} (you)` : person.name, group: "People", icon: <PersonAvatar name={person.name} /> })),
    ...who.agents.map((agent) => ({ value: `agent:${agent.ref}`, label: agent.name, group: "Agents", icon: <AgentAvatar /> })),
  ];
}

export function AssigneePicker({ who, value, onChange, look = "value", disabled }: Common & { who: Who; value: AssigneeValue | undefined; onChange: (assignee: AssigneeValue) => void }) {
  const key = assigneeKey(value);
  const options = useMemo(() => [{ value: NOBODY, label: "Nobody" }, ...assigneeOptions(who)], [who]);
  const name = key === NOBODY ? "" : value!.kind === WorkAssigneeKind.PERSON ? who.personName(value!.id) : who.agentName(value!.id);
  return (
    <Combobox
      aria-label="Assignee"
      disabled={disabled}
      options={options}
      value={key}
      onChange={(next) => next !== null && next !== key && onChange(assigneeFromKey(next))}
      panelClassName="forge-ui"
      searchPlaceholder="Find a person or agent"
      trigger={comboTrigger({
        label: `Assignee: ${name || "nobody"}`,
        look,
        children: name ? (
          <>
            {value!.kind === WorkAssigneeKind.AGENT ? <AgentAvatar /> : <PersonAvatar name={who.personInitialName(value!.id)} />}
            <span className="truncate">{name}</span>
          </>
        ) : (
          unset("Nobody")
        ),
      })}
    />
  );
}

export function PersonPicker({ who, value, onChange, label, look = "value", disabled }: Common & { who: Who; value: string; label: string; onChange: (userId: string) => void }) {
  const options = useMemo(
    () => [{ value: NOBODY, label: "Nobody" }, ...who.people.map((person) => ({ value: person.id, label: person.name, icon: <PersonAvatar name={person.name} /> }))],
    [who.people],
  );
  return (
    <Combobox
      aria-label={label}
      disabled={disabled}
      options={options}
      value={value || NOBODY}
      onChange={(next) => next !== null && onChange(next === NOBODY ? "" : next)}
      panelClassName="forge-ui"
      searchPlaceholder="Find a person"
      trigger={comboTrigger({
        label: `${label}: ${value ? who.personName(value) : "nobody"}`,
        look,
        children: value ? (
          <>
            <PersonAvatar name={who.personInitialName(value)} />
            <span className="truncate">{who.personName(value)}</span>
          </>
        ) : (
          unset("Nobody")
        ),
      })}
    />
  );
}

export function GoalPicker({
  goals,
  value,
  onChange,
  look = "value",
  disabled,
  label = "Goal",
  exclude,
}: Common & { goals: readonly WorkGoal[]; value: string; onChange: (goalId: string) => void; label?: string; exclude?: ReadonlySet<string> }) {
  const byId = useMemo(() => new Map(goals.map((goal) => [goal.id, goal])), [goals]);
  const options = useMemo(
    () => [
      { value: NOBODY, label: "No goal" },
      ...goals
        .filter((goal) => !exclude?.has(goal.id) && (!goal.closedAt || goal.id === value))
        .map((goal) => ({ value: goal.id, label: goal.title, description: byId.get(goal.parentGoalId)?.title })),
    ],
    [goals, byId, exclude, value],
  );
  const goal = byId.get(value);
  return (
    <Combobox
      aria-label={label}
      disabled={disabled}
      options={options}
      value={value || NOBODY}
      onChange={(next) => next !== null && next !== (value || NOBODY) && onChange(next === NOBODY ? "" : next)}
      panelClassName="forge-ui"
      searchPlaceholder="Find a goal"
      trigger={comboTrigger({
        label: `${label}: ${goal?.title ?? "none"}`,
        look,
        children: goal ? (
          <>
            <Target className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            <span className="min-w-0 break-words">{goal.title}</span>
          </>
        ) : (
          unset("No goal")
        ),
      })}
    />
  );
}

export function TagPicker({
  tags,
  value,
  onChange,
  look = "value",
  disabled,
  children,
}: Common & { tags: ReadonlyMap<string, WorkTag>; value: readonly string[]; onChange: (tagIds: string[]) => void; children?: ReactNode }) {
  const options = useMemo(
    () => [...tags.keys()].map((id) => ({ value: id, label: tagPath(tags, id) })).sort((a, b) => a.label.localeCompare(b.label)),
    [tags],
  );
  const names = value.map((id) => tagPath(tags, id)).filter(Boolean);
  return (
    <Combobox
      multiple
      aria-label="Tags"
      disabled={disabled}
      options={options}
      value={[...value]}
      onChange={onChange}
      panelClassName="forge-ui"
      searchPlaceholder="Find a tag"
      emptyMessage="No such tag. Add tags in Tasks settings."
      trigger={comboTrigger({ label: `Tags: ${names.join(", ") || "none"}`, look, many: true, children: names.length ? (children ?? names.join(", ")) : unset("No tags") })}
    />
  );
}

export function ProjectsPicker({
  projects,
  value,
  onChange,
  look = "value",
  disabled,
  children,
  hidden = 0,
}: Common & {
  projects: readonly { id: string; name: string }[];
  value: readonly string[];
  onChange: (projectIds: string[]) => void;
  children?: ReactNode;
  /** How many more projects it has that the reader may not see. A save keeps them. */
  hidden?: number;
}) {
  const options = useMemo(() => projects.map((project) => ({ value: project.id, label: project.name })), [projects]);
  const names = value.map((id) => projects.find((project) => project.id === id)?.name).filter(Boolean);
  const unseen = hidden === 1 ? "Private project" : hidden ? `${hidden} private projects` : "";
  const shown = value.length ? (children ?? names.join(", ")) : null;
  return (
    <Combobox
      multiple
      aria-label="Projects"
      disabled={disabled}
      options={options}
      value={[...value]}
      onChange={onChange}
      panelClassName="forge-ui"
      searchPlaceholder="Find a project"
      trigger={comboTrigger({
        label: `Projects: ${[...names, unseen].filter(Boolean).join(", ") || "none"}`,
        look,
        many: true,
        children:
          shown || unseen ? (
            <>
              {shown}
              {unseen && (
                <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                  <Lock className="size-3.5" aria-hidden="true" />
                  {unseen}
                </span>
              )}
            </>
          ) : (
            unset("No project")
          ),
      })}
    />
  );
}
