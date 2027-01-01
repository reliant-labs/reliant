// Copyright (c) 2026 Reliant Labs

/**
 * Lanes and tags (`/tasks/settings`), the org's and shared by every project:
 * add, rename, reorder, recategorize and delete lanes; add, rename, nest and
 * delete tags. A lane's category is what agents and workflows go by, and the
 * board needs a triage, a ready, a done and a dropped lane.
 */

import { useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, Plus, Trash2 } from "lucide-react";
import { useId, useRef, useState, type FormEvent, type KeyboardEvent } from "react";

import Button from "@/components/forge-ui/button";
import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import { WorkLaneCategory, type WorkLane, type WorkTag } from "@/gen/reliant/v1/work_pb";
import { useListWorkTasks, workServiceKeys } from "@/hooks/work-service-hooks_gen";
import { cn } from "@/lib/utils";

import { holdPlace } from "../shared/focus";
import { LaneIcon } from "../shared/icons";
import { CATEGORIES, categoryLabel, tagPath } from "../shared/model";
import { LanePicker } from "../shared/pickers";
import { useLanes, useTags } from "../shared/queries";
import { Field, FOCUS_RING, LoadError, Loading, RowList, WriteError } from "../shared/ui";
import { useWorkOrgId, WorkShell } from "../shared/WorkShell";
import { useWorkWrite } from "../shared/writes";

const REQUIRED = [WorkLaneCategory.TRIAGE, WorkLaneCategory.READY, WorkLaneCategory.DONE, WorkLaneCategory.DROPPED];

export function SettingsPage() {
  return (
    <WorkShell testId="work-settings">
      <Settings />
    </WorkShell>
  );
}

function Settings() {
  const orgId = useWorkOrgId();
  return (
    <div className="mx-auto max-w-3xl space-y-10">
      <header>
        <h1 className="text-title text-foreground">Lanes and tags</h1>
        <p className="text-ui text-muted-foreground">Shared by every project in the organization.</p>
      </header>
      <Lanes orgId={orgId} />
      <Tags orgId={orgId} />
    </div>
  );
}

/**
 * A name edited in place: Enter or leaving the field saves, Escape puts it
 * back. A refused name is sent again only by Enter: leaving the field is often
 * a press on something else.
 */
function NameField({ label, value, onSave }: { label: string; value: string; onSave: (name: string) => Promise<boolean> }) {
  const [text, setText] = useState(value);
  const [seen, setSeen] = useState(value);
  // Someone else's rename replaces what is shown, unless it is being retyped.
  if (seen !== value) {
    setSeen(value);
    if (text === seen) setText(value);
  }
  const saving = useRef("");
  const refused = useRef("");
  const id = useId();
  const save = async () => {
    const name = text.trim();
    if (!name) return setText(value);
    // Leaving the field while Enter's write is out sends nothing more.
    if (name === value || name === saving.current) return;
    saving.current = name;
    refused.current = (await onSave(name)) ? "" : name;
    saving.current = "";
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === "Enter") void save();
    else if (event.key === "Escape" && text !== value) {
      event.stopPropagation();
      setText(value);
    }
  };
  return (
    <>
      <label htmlFor={id} className="sr-only">
        {label}
      </label>
      <input
        id={id}
        value={text}
        onChange={(event) => setText(event.target.value)}
        onBlur={() => text.trim() !== refused.current && void save()}
        onKeyDown={onKeyDown}
        className={cn("min-w-0 flex-1 rounded-md border border-transparent bg-transparent px-2 py-1 text-ui text-foreground hover:border-border focus:border-border", FOCUS_RING)}
      />
    </>
  );
}

function CategoryMenu({ value, label, onChange, locked }: { value: WorkLaneCategory; label: string; onChange: (category: WorkLaneCategory) => void; locked?: boolean }) {
  return (
    <DropdownMenu
      align="right"
      menuClassName="forge-ui min-w-44"
      disabled={locked}
      groups={[
        {
          selection: "single",
          items: CATEGORIES.map((category) => ({
            label: categoryLabel(category),
            icon: <LaneIcon category={category} />,
            checked: category === value,
            onClick: () => category !== value && onChange(category),
          })),
        },
      ]}
      trigger={(props) => (
        <button
          {...props}
          type="button"
          disabled={locked}
          aria-label={`${label}: ${categoryLabel(value)}`}
          title={locked ? "The only lane of this kind, which every board needs" : "What agents and workflows take this lane to be"}
          className={cn("flex w-32 shrink-0 items-center gap-2 rounded-md px-2 py-1 text-ui text-muted-foreground enabled:hover:bg-foreground/5 enabled:hover:text-foreground", FOCUS_RING)}
        >
          <LaneIcon category={value} />
          {categoryLabel(value)}
        </button>
      )}
    />
  );
}

const ICON_BUTTON = cn("rounded-md p-1.5 text-muted-foreground hover:bg-foreground/10 hover:text-foreground aria-disabled:cursor-default aria-disabled:opacity-30 aria-disabled:hover:bg-transparent", FOCUS_RING);

function Lanes({ orgId }: { orgId: string }) {
  const lanes = useLanes(orgId);
  const client = useQueryClient();
  const { run, error, clearError, busy } = useWorkWrite();
  const [deleting, setDeleting] = useState<WorkLane | null>(null);
  // Taken from the row's button: the dialog is where focus is when it goes.
  const place = useRef<() => void>(() => undefined);
  const [name, setName] = useState("");
  const [category, setCategory] = useState(WorkLaneCategory.IN_PROGRESS);
  const [said, setSaid] = useState("");
  const nameId = useId();
  const headingId = useId();

  const onlyOfItsKind = (lane: WorkLane) => REQUIRED.includes(lane.category) && lanes.lanes.filter((other) => other.category === lane.category).length === 1;

  const reorder = async (lane: WorkLane, by: -1 | 1) => {
    const ids = lanes.lanes.map((other) => other.id);
    const at = ids.indexOf(lane.id);
    if (busy || at + by < 0 || at + by >= ids.length) return;
    [ids[at], ids[at + by]] = [ids[at + by]!, ids[at]!];
    const result = await run((m) => m.reorderWorkLanes({ orgId, laneIds: ids }));
    // A lane added or removed meanwhile refuses the order: read them again.
    await client.invalidateQueries({ queryKey: workServiceKeys.all });
    if (!result.ok) return;
    setSaid(`${lane.name} is now lane ${at + by + 1} of ${ids.length}.`);
  };

  const add = async (event: FormEvent) => {
    event.preventDefault();
    if (!name.trim() || busy) return;
    const result = await run((m) => m.createWorkLane({ orgId, name: name.trim(), category }));
    if (!result.ok) return;
    setName("");
    document.getElementById(nameId)?.focus();
  };

  return (
    <section aria-labelledby={headingId} className="space-y-3">
      <h2 id={headingId} className="text-section text-foreground">
        Lanes
      </h2>
      <p role="status" className="sr-only">
        {said}
      </p>
      {lanes.isPending ? (
        <Loading label="Reading the lanes" rows={5} />
      ) : lanes.error && !lanes.lanes.length ? (
        <LoadError title="Couldn't read the lanes" onRetry={() => void lanes.refetch()} />
      ) : (
        <RowList>
          {lanes.lanes.map((lane, i) => (
            <li key={lane.id} aria-label={lane.name} className="flex flex-wrap items-center gap-x-2 gap-y-1 px-2 py-1.5 sm:flex-nowrap">
              <NameField
                label={`Name of the ${lane.name} lane`}
                value={lane.name}
                onSave={async (next) => (await run((m) => m.updateWorkLane({ orgId, laneId: lane.id, name: next }))).ok}
              />
              <CategoryMenu
                value={lane.category}
                label={`Kind of ${lane.name}`}
                locked={onlyOfItsKind(lane)}
                onChange={(next) => void run((m) => m.updateWorkLane({ orgId, laneId: lane.id, category: next }))}
              />
              <span className="ml-auto flex shrink-0">
                <button type="button" aria-label={`Move ${lane.name} up`} aria-disabled={i === 0 || undefined} onClick={() => void reorder(lane, -1)} className={ICON_BUTTON}>
                  <ArrowUp className="size-4" aria-hidden="true" />
                </button>
                <button
                  type="button"
                  aria-label={`Move ${lane.name} down`}
                  aria-disabled={i === lanes.lanes.length - 1 || undefined}
                  onClick={() => void reorder(lane, 1)}
                  className={ICON_BUTTON}
                >
                  <ArrowDown className="size-4" aria-hidden="true" />
                </button>
                <button
                  type="button"
                  aria-label={`Delete ${lane.name}`}
                  aria-disabled={onlyOfItsKind(lane) || undefined}
                  title={onlyOfItsKind(lane) ? `The only ${categoryLabel(lane.category).toLowerCase()} lane, which every board needs` : "Delete"}
                  onClick={() => {
                    if (onlyOfItsKind(lane)) return;
                    place.current = holdPlace();
                    setDeleting(lane);
                  }}
                  className={ICON_BUTTON}
                >
                  <Trash2 className="size-4" aria-hidden="true" />
                </button>
              </span>
            </li>
          ))}
        </RowList>
      )}
      {/* Under the list, so that its going never moves a row from under a press. */}
      <WriteError message={error} onDismiss={clearError} />
      <form onSubmit={(event) => void add(event)} className="flex flex-wrap items-center gap-2">
        <label htmlFor={nameId} className="sr-only">
          New lane name
        </label>
        <div className="min-w-48 flex-1">
          <Input id={nameId} value={name} onChange={(event) => setName(event.target.value)} placeholder="New lane name" />
        </div>
        <CategoryMenu value={category} label="Kind of the new lane" onChange={setCategory} />
        <Button type="submit" variant="outline" leftIcon={<Plus />} disabled={!name.trim()} loading={busy}>
          Add lane
        </Button>
      </form>
      {deleting && (
        <DeleteLane
          orgId={orgId}
          lane={deleting}
          lanes={lanes.lanes}
          onClose={() => setDeleting(null)}
          onDeleted={() => {
            // What was refused about the lane goes with it.
            clearError();
            setDeleting(null);
            place.current();
          }}
        />
      )}
    </section>
  );
}

function DeleteLane({ orgId, lane, lanes, onClose, onDeleted }: { orgId: string; lane: WorkLane; lanes: WorkLane[]; onClose: () => void; onDeleted: () => void }) {
  const others = lanes.filter((other) => other.id !== lane.id);
  // Where its tasks most likely belong: another lane of its kind, else the first.
  const [target, setTarget] = useState(() => (others.find((other) => other.category === lane.category) ?? others[0])?.id ?? "");
  // Every project's tasks: deleting the lane moves them all.
  const tasks = useListWorkTasks({ orgId, laneIds: [lane.id], pageSize: 1 }, { staleTime: 0, enabled: !!orgId });
  const total = tasks.data?.totalCount;
  const { run, error, clearError, busy } = useWorkWrite();
  const remove = async () => {
    const result = await run((m) => m.deleteWorkLane({ orgId, laneId: lane.id, moveToLaneId: target }));
    if (result.ok) onDeleted();
  };
  return (
    <Modal
      open
      onClose={onClose}
      size="sm"
      className="forge-ui"
      title={`Delete the ${lane.name} lane?`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="danger" onClick={() => void remove()} loading={busy} disabled={total === undefined}>
            Delete lane
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-ui text-foreground">
        {tasks.isError ? (
          <LoadError title="Couldn't count its tasks" onRetry={() => void tasks.refetch()} />
        ) : total === undefined ? (
          <Loading label="Counting its tasks" rows={1} />
        ) : total === 0 ? (
          <p>It holds no tasks.</p>
        ) : (
          <Field label={`Move its ${total} task${total === 1 ? "" : "s"} to`}>
            <LanePicker lanes={others} value={target} onChange={setTarget} look="field" />
          </Field>
        )}
        <WriteError message={error} onDismiss={clearError} />
      </div>
    </Modal>
  );
}

interface TagNode {
  tag: WorkTag;
  depth: number;
  hasChildren: boolean;
}

/** The tags as a tree, each level by name. */
function tagRows(tags: readonly WorkTag[]): TagNode[] {
  const known = new Set(tags.map((tag) => tag.id));
  const under = new Map<string, WorkTag[]>();
  for (const tag of tags) {
    const parent = known.has(tag.parentTagId) ? tag.parentTagId : "";
    under.set(parent, [...(under.get(parent) ?? []), tag]);
  }
  const out: TagNode[] = [];
  const walk = (parent: string, depth: number) => {
    for (const tag of [...(under.get(parent) ?? [])].sort((a, b) => a.name.localeCompare(b.name))) {
      out.push({ tag, depth, hasChildren: under.has(tag.id) });
      walk(tag.id, depth + 1);
    }
  };
  walk("", 0);
  return out;
}

/** A tag and every tag under it: what it cannot be moved into. */
function within(tags: readonly WorkTag[], id: string): Set<string> {
  const out = new Set([id]);
  for (let grew = true; grew; ) {
    grew = false;
    for (const tag of tags) {
      if (!out.has(tag.id) && out.has(tag.parentTagId)) {
        out.add(tag.id);
        grew = true;
      }
    }
  }
  return out;
}

function ParentMenu({ tags, byId, value, label, exclude, onChange }: { tags: readonly WorkTag[]; byId: ReadonlyMap<string, WorkTag>; value: string; label: string; exclude?: ReadonlySet<string>; onChange: (tagId: string) => void }) {
  const current = value ? tagPath(byId, value) : "No parent";
  const items = [
    { id: "", name: "No parent" },
    ...tags.filter((tag) => !exclude?.has(tag.id)).map((tag) => ({ id: tag.id, name: tagPath(byId, tag.id) })).sort((a, b) => a.name.localeCompare(b.name)),
  ];
  return (
    <DropdownMenu
      align="right"
      menuClassName="forge-ui max-h-80 min-w-48 overflow-y-auto"
      groups={[{ selection: "single", items: items.map((item) => ({ label: item.name, checked: item.id === value, onClick: () => item.id !== value && onChange(item.id) })) }]}
      trigger={(props) => (
        <button {...props} type="button" aria-label={`${label}: ${current}`} className={cn("w-36 shrink-0 truncate rounded-md px-2 py-1 text-left text-ui text-muted-foreground hover:bg-foreground/5 hover:text-foreground", FOCUS_RING)}>
          {current}
        </button>
      )}
    />
  );
}

function Tags({ orgId }: { orgId: string }) {
  const { tags, byId } = useTags(orgId);
  const { run, error, clearError, busy } = useWorkWrite();
  const [deleting, setDeleting] = useState<WorkTag | null>(null);
  const place = useRef<() => void>(() => undefined);
  const [name, setName] = useState("");
  const [parent, setParent] = useState("");
  const nameId = useId();
  const headingId = useId();

  const add = async (event: FormEvent) => {
    event.preventDefault();
    if (!name.trim() || busy) return;
    const result = await run((m) => m.createWorkTag({ orgId, name: name.trim(), parentTagId: parent }));
    if (!result.ok) return;
    setName("");
    document.getElementById(nameId)?.focus();
  };

  const remove = async (tag: WorkTag) => {
    const result = await run((m) => m.deleteWorkTag({ orgId, tagId: tag.id }));
    if (result.ok) {
      if (parent === tag.id) setParent("");
      setDeleting(null);
      place.current();
    }
  };

  return (
    <section aria-labelledby={headingId} className="space-y-3">
      <h2 id={headingId} className="text-section text-foreground">
        Tags
      </h2>
      {tags.length > 0 && (
        <RowList>
          {tagRows(tags).map(({ tag, depth, hasChildren }) => (
            <li key={tag.id} aria-label={tagPath(byId, tag.id)} className="flex items-center gap-2 px-2 py-1.5">
              <span className="flex min-w-0 flex-1" style={{ paddingLeft: `${depth * 1.25}rem` }}>
                <NameField label={`Name of the ${tag.name} tag`} value={tag.name} onSave={async (next) => (await run((m) => m.updateWorkTag({ orgId, tagId: tag.id, name: next }))).ok} />
              </span>
              <ParentMenu
                tags={tags}
                byId={byId}
                value={tag.parentTagId}
                label={`Under, for ${tag.name}`}
                exclude={within(tags, tag.id)}
                onChange={(parentTagId) => void run((m) => m.updateWorkTag({ orgId, tagId: tag.id, parentTagId }))}
              />
              <button
                type="button"
                aria-label={`Delete ${tag.name}`}
                aria-disabled={hasChildren || undefined}
                title={hasChildren ? "Move or delete the tags under it first" : "Delete"}
                onClick={() => {
                  if (hasChildren) return;
                  place.current = holdPlace();
                  setDeleting(tag);
                }}
                className={ICON_BUTTON}
              >
                <Trash2 className="size-4" aria-hidden="true" />
              </button>
            </li>
          ))}
        </RowList>
      )}
      <WriteError message={deleting ? null : error} onDismiss={clearError} />
      <form onSubmit={(event) => void add(event)} className="flex flex-wrap items-center gap-2">
        <label htmlFor={nameId} className="sr-only">
          New tag name
        </label>
        <div className="min-w-48 flex-1">
          <Input id={nameId} value={name} onChange={(event) => setName(event.target.value)} placeholder="New tag name" />
        </div>
        <ParentMenu tags={tags} byId={byId} value={parent} label="Under, for the new tag" onChange={setParent} />
        <Button type="submit" variant="outline" leftIcon={<Plus />} disabled={!name.trim()} loading={busy && !deleting}>
          Add tag
        </Button>
      </form>
      {deleting && (
        <Modal
          open
          onClose={() => setDeleting(null)}
          size="sm"
          className="forge-ui"
          title={`Delete the ${tagPath(byId, deleting.id)} tag?`}
          footer={
            <>
              <Button variant="ghost" onClick={() => setDeleting(null)}>
                Cancel
              </Button>
              <Button variant="danger" onClick={() => void remove(deleting)} loading={busy}>
                Delete tag
              </Button>
            </>
          }
        >
          <div className="space-y-3 text-ui text-foreground">
            <p>It is taken off every task and goal that has it.</p>
            <WriteError message={error} onDismiss={clearError} />
          </div>
        </Modal>
      )}
    </section>
  );
}
