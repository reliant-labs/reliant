// Copyright (c) 2026 Reliant Labs

/**
 * An admin action's response laid out from its JSON Schema: its own values in
 * a card, each nested message a titled section, each repeated message a
 * table, and under the table what its rows nest, row by row. Everything the
 * app answered is on the page; nothing about any one app is known here.
 *
 * Two bounds keep a large answer readable. Rows' nested sections are drawn
 * ROW_SECTIONS at a time, and nesting past MAX_LIST_DEPTH lists is a
 * key/value tree.
 */

import { useState, type ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import type { JsonSchema } from "@/lib/jsonSchema";
import { cn } from "@/lib/utils";

import ConsoleSection from "../../Console/parts/ConsoleSection";
import { columnsOf, fieldsOf, isEmptyValue, kindFor, resolveNode, rowTitle, valueOf, type ResultField } from "./responseShape";
import { isPagingField } from "./resultPages";
import { rowSubjectOf } from "./resultRows";
import { ResultTable } from "./ResultTable";
import { ResultValue, ValueTree } from "./ResultValue";

const ROW_SECTIONS = 10;
const MAX_LIST_DEPTH = 2;
/** A message with more values than this takes the whole width instead of a card beside others. */
const NARROW_FIELDS = 6;

/** A row picked from a list whose items are rows of a subject. */
export interface ResultRow {
  /** Where it is in the response, `stores.0.devices.2`: what makes it this row, whichever page or sort shows it. */
  at: string;
  index: number;
  subject: string;
  /** Its list, under the row that holds it: "Northwind", "Devices". */
  trail: readonly string[];
  row: unknown;
  fields: readonly ResultField[];
  root: JsonSchema | undefined;
}

export interface ResultRows {
  openAt: string | null;
  onOpen: (row: ResultRow) => void;
}

interface Context {
  root: JsonSchema | undefined;
  /** What a CSV of `list` is called. */
  csvName: (list: ResultField) => string;
  /** Rows of a subject open; without it none do. */
  rows?: ResultRows;
}

/** How a list's rows open, for one whose items are rows of a subject. `at` is the list's place. */
function openable({ root, rows: open }: Context, list: ResultField, fields: readonly ResultField[], rows: readonly unknown[], at: string, trail: readonly string[]) {
  const subject = rowSubjectOf(list);
  if (!open || !subject) return undefined;
  const index = rows.findIndex((_, i) => `${at}.${i}` === open.openAt);
  return {
    index: index < 0 ? null : index,
    label: (row: unknown) => rowTitle(row, fields),
    onOpen: (i: number) => open.onOpen({ at: `${at}.${i}`, index: i, subject, trail: [...trail, list.label], row: rows[i], fields, root }),
  };
}

/** A place in the response as its field path: the rows' numbers left out. */
const fieldPath = (at: string) => at.replace(/\.\d+(?=\.)/g, "");

/** A message's fields by how they are laid out, those with nothing in them apart. */
function split(fields: readonly ResultField[], value: unknown) {
  const values: ResultField[] = [];
  const trees: ResultField[] = [];
  const messages: ResultField[] = [];
  const lists: ResultField[] = [];
  const empty: ResultField[] = [];
  for (const field of fields) {
    const own = valueOf(value, field);
    const kind = kindFor(field, own);
    if (field.redacted) values.push(field);
    else if (kind === "message") (isEmptyValue(own) ? empty : messages).push(field);
    else if (kind === "list") (isEmptyValue(own) ? empty : lists).push(field);
    else if (kind === "json") (isEmptyValue(own) ? empty : trees).push(field);
    else values.push(field);
  }
  return { values, trees, messages, lists, empty };
}

const rowsOf = (value: unknown, list: ResultField): unknown[] => {
  const rows = valueOf(value, list);
  return Array.isArray(rows) ? rows : [];
};

function itemFields({ root }: Context, list: ResultField, rows: readonly unknown[]): ResultField[] {
  return fieldsOf(root, resolveNode(root, list.schema.items).schema, rows);
}

function Empty({ fields }: { fields: readonly ResultField[] }) {
  if (fields.length === 0) return null;
  return <p className="text-meta text-ink-muted">Empty: {fields.map((field) => field.label).join(", ")}</p>;
}

/** A message's values as label over value, then what it nests, inside one card. */
export function MessageBody({
  context,
  value,
  fields,
  at,
  trail,
  narrow,
}: {
  context: Context;
  value: unknown;
  fields: readonly ResultField[];
  /** The message's place in the response, "" or ending in a dot. */
  at: string;
  /** The row it belongs to, for a heading. */
  trail: readonly string[];
  narrow?: boolean;
}) {
  const { values, trees, messages, lists, empty } = split(fields, value);
  return (
    <div className="space-y-4">
      {values.length > 0 && (
        <dl className={cn("grid gap-x-6 gap-y-3", narrow ? "grid-cols-[repeat(auto-fill,minmax(7rem,1fr))]" : "grid-cols-[repeat(auto-fill,minmax(11rem,1fr))]")}>
          {values.map((field) => (
            <div key={field.key} className="min-w-0">
              <dt className="text-meta text-ink-muted" title={field.description}>
                {field.label}
              </dt>
              <dd className="min-w-0 text-ui text-ink [overflow-wrap:anywhere]" data-field={fieldPath(at + field.key)}>
                <ResultValue field={field} row={value} long />
              </dd>
            </div>
          ))}
        </dl>
      )}
      {trees.map((field) => (
        <Nested key={field.key} title={field.label}>
          <ValueTree value={valueOf(value, field)} schema={field.schema} root={context.root} />
        </Nested>
      ))}
      {messages.map((field) => {
        const child = valueOf(value, field);
        return (
          <Nested key={field.key} title={field.label}>
            <MessageBody context={context} value={child} fields={fieldsOf(context.root, field.schema, [child])} at={`${at}${field.key}.`} trail={trail} narrow={narrow} />
          </Nested>
        );
      })}
      {lists.map((list) => {
        const rows = rowsOf(value, list);
        const items = itemFields(context, list, rows);
        return (
          <ResultTable
            key={list.key}
            nested
            title={list.label}
            label={[...trail, list.label].join(", ")}
            columns={columnsOf(items)}
            rows={rows}
            csvName={context.csvName(list)}
            open={openable(context, list, items, rows, at + list.key, trail)}
          />
        );
      })}
      <Empty fields={empty} />
    </div>
  );
}

function Nested({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="space-y-2 border-t border-border-subtle pt-3">
      <h4 className="text-meta font-medium text-ink">{title}</h4>
      {children}
    </div>
  );
}

/** Nested messages as cards: the short ones side by side, then each long one across the whole width. */
function MessageCards({ context, value, messages, at, trail }: { context: Context; value: unknown; messages: readonly ResultField[]; at: string; trail: readonly string[] }) {
  const cards = messages.map((field) => {
    const child = valueOf(value, field);
    const fields = fieldsOf(context.root, field.schema, [child]);
    return { field, child, fields, wide: fields.length > NARROW_FIELDS || fields.some((f) => f.kind === "list") };
  });
  const card = ({ field, child, fields, wide }: (typeof cards)[number]) => (
    <ConsoleSection key={field.key} as="h3" title={field.label}>
      <MessageBody context={context} value={child} fields={fields} at={`${at}${field.key}.`} trail={trail} narrow={!wide} />
    </ConsoleSection>
  );
  const narrow = cards.filter((c) => !c.wide);
  return (
    <>
      {narrow.length > 0 && <div className="grid grid-cols-[repeat(auto-fit,minmax(min(15rem,100%),1fr))] gap-4">{narrow.map(card)}</div>}
      {cards.filter((c) => c.wide).map(card)}
    </>
  );
}

/** A list: its table, then each row's nested messages and lists under the row's name. */
function ListSection({
  context,
  list,
  rows,
  trail,
  depth,
  at,
  footer,
}: {
  context: Context;
  list: ResultField;
  rows: readonly unknown[];
  trail: readonly string[];
  depth: number;
  /** The list's place in the response. */
  at: string;
  footer?: ReactNode;
}) {
  const [sections, setSections] = useState(ROW_SECTIONS);
  const fields = itemFields(context, list, rows);
  const nested = fields.filter((field) => !field.redacted && (field.kind === "message" || field.kind === "list"));
  const withNested = rows.map((row, index) => ({ row, index })).filter(({ row }) => nested.some((field) => !isEmptyValue(valueOf(row, field))));
  const here = [...trail, list.label];
  return (
    <div className="space-y-6">
      <ResultTable
        title={list.label}
        label={here.join(", ")}
        columns={columnsOf(fields)}
        rows={rows}
        csvName={context.csvName(list)}
        footer={footer}
        open={openable(context, list, fields, rows, at, trail)}
        testId={`admin-result-list-${list.name}`}
      />
      {withNested.slice(0, sections).map(({ row, index }) => (
        <RowSection key={index} context={context} row={row} fields={nested} trail={[...here, rowTitle(row, fields) || `Row ${index + 1}`]} depth={depth} at={`${at}.${index}.`} />
      ))}
      {withNested.length > sections && (
        <Button variant="outline" size="sm" onClick={() => setSections((n) => n + ROW_SECTIONS)} data-testid="admin-result-more-sections">
          Show {Math.min(ROW_SECTIONS, withNested.length - sections)} more of {withNested.length} {list.label.toLowerCase()} in full
        </Button>
      )}
    </div>
  );
}

function RowSection({ context, row, fields, trail, depth, at }: { context: Context; row: unknown; fields: readonly ResultField[]; trail: readonly string[]; depth: number; at: string }) {
  const { trees, messages, lists, empty } = split(fields, row);
  return (
    <ConsoleSection
      variant="bare"
      bodyClassName="space-y-4"
      testId="admin-result-row"
      title={
        <>
          {trail.slice(0, -1).map((part, index) => (
            <span key={index} className="text-ink-muted">
              {part} <span aria-hidden="true">›</span>{" "}
            </span>
          ))}
          {trail[trail.length - 1]}
        </>
      }
    >
      {messages.length > 0 && <MessageCards context={context} value={row} messages={messages} at={at} trail={trail.slice(-1)} />}
      {[...trees, ...(depth + 1 >= MAX_LIST_DEPTH ? lists : [])].map((field) => (
        <ConsoleSection key={field.key} as="h3" title={field.label}>
          <ValueTree value={valueOf(row, field)} schema={field.schema} root={context.root} />
        </ConsoleSection>
      ))}
      {depth + 1 < MAX_LIST_DEPTH && lists.map((list) => <ListSection key={list.key} context={context} list={list} rows={rowsOf(row, list)} trail={trail.slice(-1)} depth={depth + 1} at={at + list.key} />)}
      <Empty fields={empty} />
    </ConsoleSection>
  );
}

export function ResultView({
  schema,
  response,
  name,
  footer,
  rows,
}: {
  schema: JsonSchema | undefined;
  /** The response JSON, parsed; every page of it as one. */
  response: unknown;
  /** What its CSVs are named after: the rpc's method. */
  name: string;
  /** Under the list a page adds to: how to load more. */
  footer?: ReactNode;
  /** Lets the rows of a subject open (ResultRowPanel). */
  rows?: ResultRows;
}) {
  const context: Context = { root: schema, csvName: (list) => `${name}-${list.name}`, rows };
  const fields = fieldsOf(schema, resolveNode(schema, schema).schema, [response]).filter((field) => !isPagingField(field.name));
  if (fields.length === 0) return <p className="text-ui text-ink-muted">The app answered with no fields.</p>;
  const { values, trees, messages, lists, empty } = split(fields, response);
  // An empty list the action is about still gets its table: "None" is the answer.
  const none = empty.filter((field) => field.kind === "list");
  const tables = fields.filter((field) => lists.includes(field) || none.includes(field));
  return (
    <div className="space-y-4" data-testid="admin-run-result-response">
      {values.length > 0 && (
        <ConsoleSection title="Response">
          <MessageBody context={context} value={response} fields={values} at="" trail={[]} />
        </ConsoleSection>
      )}
      {messages.length > 0 && <MessageCards context={context} value={response} messages={messages} at="" trail={[]} />}
      {trees.map((field) => (
        <ConsoleSection key={field.key} title={field.label}>
          <ValueTree value={valueOf(response, field)} schema={field.schema} root={schema} />
        </ConsoleSection>
      ))}
      {tables.map((list) => (
        <ListSection key={list.key} context={context} list={list} rows={rowsOf(response, list)} trail={[]} depth={0} at={list.key} footer={tables.length === 1 ? footer : undefined} />
      ))}
      {tables.length !== 1 && footer && <div className="overflow-hidden rounded-xl border border-border bg-surface">{footer}</div>}
      <Empty fields={empty.filter((field) => !none.includes(field))} />
    </div>
  );
}
