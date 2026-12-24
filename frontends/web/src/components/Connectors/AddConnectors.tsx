// Copyright (c) 2026 Reliant Labs

/**
 * What can be added: accounts (they work without a machine), then tools (the
 * recommended MCP servers, which need one); and, on a first visit, the three
 * accounts to start with.
 */

import { useState } from "react";
import { Plus } from "lucide-react";

import type { AddEntry } from "@/lib/connectors";
import { cn } from "@/lib/utils";

import Button from "../forge-ui/button";
import { ConnectorMark } from "./ConnectorMark";
import { MachineNeed } from "./connectorBits";

/** How many of each a phone shows before "Show all". */
const PHONE_PREVIEW = 3;

export interface AddHandlers {
  onConnect: (entry: AddEntry) => void;
  onAdd: (entry: AddEntry) => void;
  onOtherWays: (entry: AddEntry) => void;
  onCustom: () => void;
  /** Why tools can't be added (no project), else undefined. */
  toolsBlocked?: string;
  adding: ReadonlySet<string>;
}

export function EntryButton({ entry, handlers, variant = "outline" }: { entry: AddEntry; handlers: AddHandlers; variant?: "outline" | "primary" }) {
  if (entry.kind === "account") {
    return (
      <Button variant={variant} size="sm" onClick={() => handlers.onConnect(entry)} aria-label={`Connect ${entry.name}`} className="shrink-0 touch:min-h-11">
        Connect
      </Button>
    );
  }
  return (
    <Button
      variant={variant}
      size="sm"
      onClick={() => handlers.onAdd(entry)}
      loading={handlers.adding.has(entry.mcpEntry!.name)}
      disabled={!!handlers.toolsBlocked}
      aria-label={`Add ${entry.name}`}
      className="shrink-0 touch:min-h-11"
    >
      Add
    </Button>
  );
}

function OtherWaysLink({ entry, handlers }: { entry: AddEntry; handlers: AddHandlers }) {
  if (entry.kind !== "account" || !entry.mcpEntry) return null;
  return (
    <button
      type="button"
      onClick={() => handlers.onOtherWays(entry)}
      aria-label={`Other ways to connect ${entry.name}`}
      className="rounded-md text-meta font-medium text-primary-ink hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring touch:min-h-11"
    >
      Other ways to connect
    </button>
  );
}

function Card({ entry, handlers, hidden }: { entry: AddEntry; handlers: AddHandlers; hidden: boolean }) {
  return (
    <li
      className={cn(
        "flex items-center gap-3 rounded-xl border border-border p-4 max-sm:rounded-none max-sm:border-0",
        hidden && "max-sm:hidden",
      )}
      data-testid={`add-${entry.key}`}
    >
      <ConnectorMark icon={entry.icon} name={entry.name} />
      <div className="min-w-0 flex-1">
        <p className="truncate text-ui font-medium text-foreground">{entry.name}</p>
        <p className="line-clamp-2 text-meta text-muted-foreground" title={entry.blurb}>
          {entry.blurb}
        </p>
        <OtherWaysLink entry={entry} handlers={handlers} />
      </div>
      <EntryButton entry={entry} handlers={handlers} />
    </li>
  );
}

function Group({
  title,
  needsMachine,
  intro,
  entries,
  noun,
  handlers,
  extra,
  note,
}: {
  title: string;
  needsMachine: boolean;
  intro: string;
  entries: readonly AddEntry[];
  noun: string;
  handlers: AddHandlers;
  extra?: React.ReactNode;
  /** Why the group has no entries, or that they are on their way. */
  note?: string;
}) {
  const [all, setAll] = useState(false);
  const headingId = `add-${noun}-heading`;
  return (
    <section aria-labelledby={headingId} className="space-y-3">
      <div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
          <h3 id={headingId} className="text-ui font-semibold text-foreground">
            {title}
          </h3>
          <MachineNeed needsMachine={needsMachine} />
        </div>
        <p className="mt-1 text-ui text-muted-foreground">{intro}</p>
      </div>
      {note && (
        <p role="status" className="text-ui text-muted-foreground">
          {note}
        </p>
      )}
      {(entries.length > 0 || extra) && (
      <ul className="grid gap-3 max-sm:gap-0 max-sm:divide-y max-sm:divide-border-subtle max-sm:rounded-xl max-sm:border max-sm:border-border sm:grid-cols-2 lg:grid-cols-3">
        {entries.map((entry, index) => (
          <Card key={entry.key} entry={entry} handlers={handlers} hidden={!all && index >= PHONE_PREVIEW} />
        ))}
        {extra}
      </ul>
      )}
      {!all && entries.length > PHONE_PREVIEW && (
        <button
          type="button"
          onClick={() => setAll(true)}
          className="min-h-11 rounded-md text-ui font-medium text-primary-ink hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:hidden"
        >
          Show all {entries.length} {noun}
        </button>
      )}
    </section>
  );
}

export function AddConnectors({
  heading,
  accounts,
  tools,
  toolsNote,
  handlers,
  shareWith,
  projectName,
  ownServerCard,
}: {
  heading: string;
  accounts: readonly AddEntry[];
  tools: readonly AddEntry[];
  toolsNote?: string;
  handlers: AddHandlers;
  /** The organization an account can be shared with, for its admins. */
  shareWith?: string;
  projectName?: string;
  /** Offer "Your own server" among the tools (a first visit). */
  ownServerCard: boolean;
}) {
  return (
    <section aria-labelledby="add-connector-heading" className="space-y-6">
      <h2 id="add-connector-heading" className="text-section text-foreground">
        {heading}
      </h2>
      {accounts.length > 0 && (
        <Group
          title="Accounts"
          needsMachine={false}
          intro={
            shareWith
              ? `Sign in or paste a key once. Use it yourself, or share it with everyone at ${shareWith}.`
              : "Sign in or paste a key once. It works in all your projects."
          }
          entries={accounts}
          noun="accounts"
          handlers={handlers}
        />
      )}
      <Group
        title="Tools"
        needsMachine
        intro={`${projectName ? `Add to ${projectName}, or to all projects on one machine. ` : ""}Their actions don’t get the same approval checks as accounts.`}
        entries={tools}
        noun="tools"
        handlers={handlers}
        note={toolsNote}
        extra={
          ownServerCard ? (
            <li className="flex items-center gap-3 rounded-xl border border-dashed border-border p-4 max-sm:hidden">
              <span aria-hidden className="flex size-10 shrink-0 items-center justify-center rounded-lg border border-border/60 bg-background">
                <Plus className="size-4 text-foreground" />
              </span>
              <div className="min-w-0 flex-1">
                <p className="truncate text-ui font-medium text-foreground">Your own server</p>
                <p className="truncate text-meta text-muted-foreground">Command or web address</p>
              </div>
              <Button
                variant="outline"
                size="sm"
                onClick={handlers.onCustom}
                disabled={!!handlers.toolsBlocked}
                aria-label="Add your own server"
                className="touch:min-h-11"
              >
                Add
              </Button>
            </li>
          ) : undefined
        }
      />
      <Button
        variant="outline"
        size="sm"
        leftIcon={<Plus />}
        onClick={handlers.onCustom}
        disabled={!!handlers.toolsBlocked}
        className="min-h-11 w-full sm:hidden"
      >
        Add custom MCP server
      </Button>
    </section>
  );
}

export function FirstVisit({ featured, handlers }: { featured: readonly AddEntry[]; handlers: AddHandlers }) {
  return (
    <section aria-labelledby="nothing-connected-heading" className="rounded-2xl border border-border p-4 sm:p-7">
      <h2 id="nothing-connected-heading" className="text-section text-foreground">
        Nothing connected yet
      </h2>
      <p className="mt-1 max-w-2xl text-ui text-muted-foreground">
        Connect an account so your agents and automations can work with it. You sign in once, and it works in all your projects.
      </p>
      {featured.length > 0 && (
        <ul className="mt-4 grid gap-3 sm:grid-cols-3">
          {featured.map((entry) => (
            <li key={entry.key} className="flex flex-col gap-3 rounded-xl border border-border p-4" data-testid={`featured-${entry.key}`}>
              <div className="flex items-center gap-3">
                <ConnectorMark icon={entry.icon} name={entry.name} />
                <div className="min-w-0">
                  <p className="text-ui font-medium text-foreground">{entry.name}</p>
                  <p className="text-meta text-muted-foreground">{entry.blurb}</p>
                </div>
              </div>
              <div className="mt-auto flex flex-wrap items-center gap-x-4 gap-y-2">
                <EntryButton entry={entry} handlers={handlers} variant="primary" />
                <OtherWaysLink entry={entry} handlers={handlers} />
              </div>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
