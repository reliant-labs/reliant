// Copyright (c) 2026 Reliant Labs

/**
 * A title, description or definition of done, edited in place.
 *
 * The write sends the version the person started editing from. If someone else
 * changed the task meanwhile the server answers ABORTED: their version is read
 * again and shown beside the draft, which stays as typed, and only a second,
 * explicit save replaces theirs.
 */

import { Pencil, Plus } from "lucide-react";
import { useId, useState, type KeyboardEvent, type ReactNode } from "react";

import { SafeMarkdown } from "@/components/Chat/SafeMarkdown";
import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Textarea from "@/components/forge-ui/textarea";
import type { workServiceMutations } from "@/hooks/work-service-hooks_gen";
import { cn } from "@/lib/utils";

import { useFocusOnClose } from "./focus";
import { FOCUS_RING, WriteError } from "./ui";
import { useWorkWrite } from "./writes";

type Mutations = ReturnType<typeof workServiceMutations>;

interface Draft {
  text: string;
  /** What the field held, and the version read, when editing began. */
  from: string;
  version: number;
  /** A save was refused because it moved on: the next one is a choice made looking at theirs. */
  conflicted: boolean;
}

interface EditableProps {
  value: string;
  version: number;
  /** What the field is, for its controls' names: "title", "description". */
  label: string;
  save: (m: Mutations, value: string, expectedVersion: number) => Promise<unknown>;
  required?: boolean;
}

function useDraft({ value, version, save, required }: EditableProps) {
  const [draft, setDraft] = useState<Draft | null>(null);
  const { run, error, clearError, busy } = useWorkWrite();
  const start = () => {
    clearError();
    setDraft({ text: value, from: value, version, conflicted: false });
  };
  const cancel = () => {
    clearError();
    setDraft(null);
  };
  const submit = async () => {
    if (!draft || busy || (required && !draft.text.trim())) return;
    if (draft.text === value) return cancel();
    const expected = draft.conflicted ? version : draft.version;
    const result = await run((m) => save(m, draft.text, expected));
    if (result.ok) setDraft(null);
    else if (result.stale) setDraft((d) => d && { ...d, conflicted: true });
  };
  const change = (text: string) => setDraft((d) => d && { ...d, text });
  const opener = useFocusOnClose<HTMLButtonElement>(draft !== null);
  return { draft, start, cancel, submit, change, error, clearError, busy, opener };
}

function Theirs({ draft, value, label }: { draft: Draft; value: string; label: string }) {
  if (!draft.conflicted || value === draft.from) return null;
  return (
    <div className="rounded-md border border-border/60 bg-background p-3">
      <p className="mb-1 text-meta text-muted-foreground">Their {label}, as it is now</p>
      <div className="whitespace-pre-wrap break-words text-ui text-foreground">{value || "Nothing"}</div>
    </div>
  );
}

function Actions({ draft, busy, disabled, onCancel, onSave }: { draft: Draft; busy: boolean; disabled?: boolean; onCancel: () => void; onSave: () => void }) {
  return (
    <div className="flex justify-end gap-2">
      <Button variant="ghost" size="sm" onClick={onCancel}>
        Cancel
      </Button>
      <Button size="sm" onClick={onSave} loading={busy} disabled={disabled}>
        {draft.conflicted ? "Save mine" : "Save"}
      </Button>
    </div>
  );
}

const onKeys = (submit: () => void, cancel: () => void, multiline: boolean) => (event: KeyboardEvent) => {
  if (event.key === "Escape") {
    event.preventDefault();
    event.stopPropagation();
    cancel();
  } else if (event.key === "Enter" && (!multiline || event.metaKey || event.ctrlKey) && !event.nativeEvent.isComposing) {
    event.preventDefault();
    submit();
  }
};

/** A page's heading, with a pencil that turns it into a field. */
export function EditableTitle(props: EditableProps & { eyebrow?: ReactNode; className?: string; as?: "h1" | "h2" }) {
  const Heading = props.as ?? "h1";
  const { draft, start, cancel, submit, change, error, clearError, busy, opener } = useDraft({ ...props, required: true });
  const fieldId = useId();
  return (
    <div className={props.className}>
      {props.eyebrow}
      {draft ? (
        <div className="space-y-2">
          <label htmlFor={fieldId} className="sr-only">
            {props.label}
          </label>
          <Input id={fieldId} autoFocus value={draft.text} inputSize="lg" onChange={(e) => change(e.target.value)} onKeyDown={onKeys(submit, cancel, false)} />
          <Theirs draft={draft} value={props.value} label={props.label} />
          <Actions draft={draft} busy={busy} disabled={!draft.text.trim()} onCancel={cancel} onSave={submit} />
        </div>
      ) : (
        <div className="group flex items-start gap-2">
          <Heading className="min-w-0 break-words text-title text-foreground">{props.value}</Heading>
          <button
            ref={opener}
            type="button"
            onClick={start}
            aria-label={`Edit ${props.label}`}
            className={cn("mt-1 shrink-0 p-1 text-muted-foreground opacity-0 hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100 touch:opacity-100", FOCUS_RING)}
          >
            <Pencil className="size-4" aria-hidden="true" />
          </button>
        </div>
      )}
      <WriteError message={error} onDismiss={clearError} />
    </div>
  );
}

/** A Markdown field: read as Markdown, edited as text. */
export function EditableMarkdown(props: EditableProps & { heading?: string; addLabel: string }) {
  const { draft, start, cancel, submit, change, error, clearError, busy, opener } = useDraft(props);
  const fieldId = useId();
  const pencil = !draft && props.value && (
    <button
      ref={opener}
      type="button"
      onClick={start}
      aria-label={`Edit ${props.label}`}
      className={cn("shrink-0 p-1 text-muted-foreground opacity-0 hover:text-foreground focus-visible:opacity-100 group-hover:opacity-100 touch:opacity-100", FOCUS_RING)}
    >
      <Pencil className="size-3.5" aria-hidden="true" />
    </button>
  );
  return (
    <div className="group space-y-2">
      {props.heading && (props.value || draft) && (
        <div className="flex items-center gap-2">
          <h2 className="text-section text-foreground">{props.heading}</h2>
          {pencil}
        </div>
      )}
      {draft ? (
        <div className="space-y-2">
          <label htmlFor={fieldId} className="sr-only">
            {props.label}
          </label>
          <Textarea id={fieldId} autoFocus rows={6} value={draft.text} onChange={(e) => change(e.target.value)} onKeyDown={onKeys(submit, cancel, true)} />
          <Theirs draft={draft} value={props.value} label={props.label} />
          <Actions draft={draft} busy={busy} onCancel={cancel} onSave={submit} />
        </div>
      ) : props.value ? (
        <div className="flex items-start gap-2">
          <div className="min-w-0 flex-1 break-words text-copy text-foreground">
            <SafeMarkdown text={props.value} />
          </div>
          {!props.heading && pencil}
        </div>
      ) : (
        <button ref={opener} type="button" onClick={start} className={cn("inline-flex items-center gap-1.5 text-ui text-muted-foreground hover:text-foreground", FOCUS_RING)}>
          <Plus className="size-3.5" aria-hidden="true" />
          {props.addLabel}
        </button>
      )}
      <WriteError message={error} onDismiss={clearError} />
    </div>
  );
}
