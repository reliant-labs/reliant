// Copyright (c) 2026 Reliant Labs

/** One value of a response: a cell, a labelled field, or, past what a layout can hold, a key/value tree. */

import { Fragment } from "react";
import { EyeOff } from "lucide-react";

import Tag from "@/components/forge-ui/tag";
import type { JsonSchema } from "@/lib/jsonSchema";
import { cn } from "@/lib/utils";

import { fieldsOf, isRow, jsonText, kindFor, resolveNode, show, valueOf, type ResultField } from "./responseShape";

export function Redacted() {
  return (
    <span className="inline-flex items-center gap-1 text-ink-muted" data-testid="admin-run-result-redacted">
      <EyeOff className="h-3.5 w-3.5" aria-hidden="true" />
      Redacted
    </span>
  );
}

/** A field's value on one line. `row` is the message it sits in. */
export function ResultValue({ field, row, long }: { field: ResultField; row: unknown; long?: boolean }) {
  if (field.redacted) return <Redacted />;
  const value = valueOf(row, field);
  if (kindFor(field, value) === "strings" && Array.isArray(value) && value.length > 0) {
    return (
      <span className={cn("inline-flex gap-1", long && "flex-wrap")} title={value.map(String).join(", ")}>
        {value.map((item, index) => (
          <Tag key={index}>{String(item)}</Tag>
        ))}
      </span>
    );
  }
  const shown = show(field, value, { row, long });
  return (
    <span className={cn(shown.empty && "text-ink-muted", shown.mono && "font-mono text-code")} title={shown.title}>
      {shown.text}
    </span>
  );
}

/** Deeper than this the tree is text: indenting further leaves no width to read in. */
const TREE_MAX_DEPTH = 8;

/** Any JSON as nested keys and values, for what has no layout: a map, a Struct, nesting past the sections. */
export function ValueTree({ value, schema, root, depth = 0 }: { value: unknown; schema?: JsonSchema; root?: JsonSchema; depth?: number }) {
  if (value === null || value === undefined || value === "") return <span className="text-ink-muted">empty</span>;
  if (typeof value !== "object") return <span className="break-words font-mono text-code">{String(value)}</span>;
  if (depth >= TREE_MAX_DEPTH) return <code className="block whitespace-pre-wrap break-all font-mono text-code">{jsonText(value)}</code>;
  const node = resolveNode(root, schema).schema;
  if (Array.isArray(value)) {
    if (value.length === 0) return <span className="text-ink-muted">none</span>;
    return (
      <ol className="space-y-2">
        {value.map((item, index) => (
          <li key={index} className="border-l border-border-subtle pl-3">
            <ValueTree value={item} schema={node.items} root={root} depth={depth + 1} />
          </li>
        ))}
      </ol>
    );
  }
  // The keys the response has, and the redacted ones it had cleared.
  const fields = fieldsOf(root, node, [value]).filter((field) => field.redacted || valueOf(value, field) !== undefined);
  if (fields.length === 0) return <span className="text-ink-muted">empty</span>;
  return (
    <dl className="grid grid-cols-[minmax(8rem,max-content)_minmax(0,1fr)] gap-x-4 gap-y-1.5">
      {fields.map((field) => (
        <Fragment key={field.key}>
          <dt className="font-mono text-code text-ink-muted">{field.key}</dt>
          <dd className="min-w-0 break-words text-ink">
            {field.redacted ? <Redacted /> : <ValueTree value={isRow(value) ? valueOf(value, field) : undefined} schema={field.schema} root={root} depth={depth + 1} />}
          </dd>
        </Fragment>
      ))}
    </dl>
  );
}
