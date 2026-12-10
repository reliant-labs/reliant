// Copyright (c) 2026 Reliant Labs

/**
 * What an admin reviews before a workflow may use a connection: the exact
 * definitions a grant would bind to (PreviewWorkflowDigest), with every step
 * that names the connection, and the hosts each step's URLs name, picked out.
 * The grant dialog and an access request's Approve both show it, so an admin
 * only ever approves what they saw.
 *
 * Each definition the digest covers (the root, and every workflow it runs that
 * is not a builtin) is its own collapsible section, keyed by its workflow ref,
 * its steps highlighted at their own lines. A step that takes its connection
 * from an expression the server could not resolve (`may_name`) MAY use the
 * connection: it is listed, and highlighted, in the warning style, "may use
 * Attio (chosen at run time)". When the digest covers the project's presets
 * (a step chooses one at run time) they are listed, each with its hash and,
 * when the server sends it, its definition.
 *
 * A host a step names that is not in the connection's allowed hosts is marked:
 * the credential is never sent there, so that step fails at run time. The
 * dialogs say so once, above their buttons (RefusedStepsWarning), and still
 * let the admin grant: the refusal is the platform's, so granting is safe.
 * While the allowed list is unknown nothing is marked either way, and the
 * dialogs keep their Grant and Approve off.
 *
 * An LLM step names no host: it binds the connection for its http__request
 * tool (`connections: {http: …}`) and the model picks each URL at run time,
 * so the credential can only ever reach the connection's allowed hosts. Its
 * row lists those hosts as what the model may reach, never a host of its own.
 *
 * Invisible and direction-changing characters (bidi overrides and isolates,
 * zero-width characters, the byte-order mark) can make a definition read
 * differently from what runs, so they are shown as visible escapes, with a
 * warning.
 */

import { useEffect, useMemo, useState, type ReactNode } from "react";

import { connectionErrorMessage } from "@/hooks/connection-queries";
import {
  hostAllowed,
  isWorkflowNotReadable,
  shortDigest,
  unavailableMessage,
  type ConnectionReference,
  type DigestPreview,
  type PresetDigest,
  type WorkflowDefinition,
} from "@/hooks/connection-access-queries";
import { cn } from "@/lib/utils";

const KIND_LABELS: Record<string, string> = {
  "http/request@1": "HTTP request",
  http_request: "HTTP request",
  call_llm: "LLM call",
  workflow: "Sub-workflow",
};

function kindLabel(kind: string): string {
  return KIND_LABELS[kind] ?? (kind || "Step");
}

/**
 * The characters that change how text reads without being seen: bidi
 * embeddings, overrides, isolates and the Arabic letter mark (U+202A–202E,
 * U+2066–2069, U+061C), zero-width and directional marks (U+200B–200F), the
 * word joiner and invisible operators (U+2060–2064), the line and paragraph
 * separators (U+2028–2029), the soft hyphen (U+00AD), the Mongolian vowel
 * separator (U+180E), the Hangul fillers (U+115F, U+1160, U+3164, U+FFA0),
 * the byte-order mark (U+FEFF), tag characters (U+E0000–E007F), the
 * combining grapheme joiner (U+034F), the Khmer inherent vowels
 * (U+17B4–17B5; marks, so outside the class) and
 * variation selectors (\p{Variation_Selector}: U+FE00–FE0F, U+E0100–E01EF and
 * the Mongolian ones).
 */
const HIDDEN =
  /[\u202A-\u202E\u2066-\u2069\u061C\u200B-\u200F\u2060-\u2064\u2028\u2029\u00AD\u180E\u115F\u1160\u3164\uFFA0\uFEFF\u{E0000}-\u{E007F}]|\u034F|\u17B4|\u17B5|\p{Variation_Selector}/gu;

export function hasHiddenCharacters(text: string): boolean {
  return new RegExp(HIDDEN.source, "u").test(text);
}

/** `text` with each hidden character shown as a visible `<U+202E>` escape. */
export function revealHidden(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  for (const match of text.matchAll(HIDDEN)) {
    const at = match.index ?? 0;
    if (at > last) out.push(text.slice(last, at));
    const code = match[0].codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0");
    out.push(
      <span key={at} className="rounded-sm border border-warning-border px-0.5 text-warning-ink" title="An invisible or direction-changing character" data-hidden-char>
        {`<U+${code}>`}
      </span>,
    );
    last = at + match[0].length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}

/** revealHidden for a place that takes only a string (an `<option>`, a `title`, a toast): each hidden character as `<U+202E>`. */
export function revealHiddenText(text: string): string {
  return text.replace(HIDDEN, (c) => `<U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}>`);
}

/** `text` with any hidden character shown as an escape: for every name, ref, path and host a review shows. */
export function Reveal({ text }: { text: string }) {
  return <>{revealHidden(text)}</>;
}

/** Every string of a preview a reader takes at face value: names, refs, paths, node ids, hosts. */
function previewStrings(preview: DigestPreview): string[] {
  return [
    preview.displayName,
    ...preview.definitions.flatMap((d) => [d.yaml, d.label, d.workflowRef, d.path]),
    ...preview.references.flatMap((r) => [r.nodeId, r.workflowRef, ...r.urlHosts]),
    ...preview.presets.flatMap((p) => [p.yaml, p.name]),
  ];
}

/** The lines (1-based) of each referenced step: its first line and the indented block under it. */
export function highlightedLines(yaml: string, references: readonly ConnectionReference[]): Map<number, ConnectionReference> {
  const lines = yaml.split("\n");
  const indent = (line: string) => line.length - line.trimStart().length;
  const out = new Map<number, ConnectionReference>();
  for (const ref of references) {
    if (ref.line <= 0 || ref.line > lines.length) continue;
    const start = ref.line - 1;
    const base = indent(lines[start]);
    let end = start;
    for (let i = start + 1; i < lines.length; i++) {
      if (lines[i].trim() === "") continue;
      if (indent(lines[i]) <= base) break;
      end = i;
    }
    for (let i = start; i <= end; i++) if (!out.has(i + 1)) out.set(i + 1, ref);
  }
  return out;
}

/**
 * The digest the admin is reviewing, remembered from the first answer (per
 * `key`: a new workflow is a new review). `changed` once a later answer
 * carries another digest: the workflow was edited during the review, so the
 * admin must review the new version (`accept`) before granting or approving.
 */
export function useReviewedDigest(digest: string | undefined, key: string) {
  const [seen, setSeen] = useState<{ key: string; digest: string } | null>(null);
  useEffect(() => {
    if (digest && (!seen || seen.key !== key)) setSeen({ key, digest });
  }, [digest, key, seen]);
  const reviewed = seen?.key === key ? seen.digest : null;
  return {
    /** The digest the admin saw first; what a grant or approval names. */
    reviewed,
    changed: !!reviewed && !!digest && digest !== reviewed,
    accept: () => {
      if (digest) setSeen({ key, digest });
    },
  };
}

export function WorkflowDigestReview({
  preview,
  isLoading,
  error,
  connectionName,
  allowedHosts,
  definitionsOpen,
}: {
  preview: DigestPreview | undefined;
  isLoading: boolean;
  error: unknown;
  connectionName: string;
  /** The connection's allowed hosts; null while unknown. */
  allowedHosts: readonly string[] | null;
  /** Which definitions are open, from useDefinitionsOpen (the footer counts the rest); else the defaults. */
  definitionsOpen?: DefinitionsOpen;
}) {
  if (isLoading) {
    return (
      <p className="text-ui text-muted-foreground" role="status">
        Reading the workflow&apos;s current definition…
      </p>
    );
  }
  if (error) {
    return (
      <p role="alert" className="text-ui text-destructive-ink" data-testid="digest-error">
        {/* A private workflow's refusal says what to do: shown as the server wrote it. */}
        {isWorkflowNotReadable(error)
          ? connectionErrorMessage(error)
          : `Could not read the workflow, so it cannot be reviewed: ${connectionErrorMessage(error)}`}
      </p>
    );
  }
  if (!preview) return null;

  const hidden = previewStrings(preview).some(hasHiddenCharacters) || (allowedHosts ?? []).some(hasHiddenCharacters);
  const rootRef = preview.definitions[0]?.workflowRef ?? "";
  return (
    <div className="space-y-4" data-testid="digest-review">
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-ui">
        <dt className="text-muted-foreground">Workflow</dt>
        <dd className="min-w-0 truncate font-medium text-foreground" title={preview.displayName || undefined}>
          {preview.displayName ? revealHidden(preview.displayName) : "Unnamed workflow"}
        </dd>
        <dt className="text-muted-foreground">Version</dt>
        <dd className="min-w-0">
          {preview.digest ? (
            <code className="font-mono text-code text-foreground" title={preview.digest} data-testid="digest-version">
              {shortDigest(preview.digest)}
            </code>
          ) : (
            <span className="text-muted-foreground">None</span>
          )}
        </dd>
      </dl>

      {hidden && (
        <p role="alert" className="rounded-md border border-warning-border px-3 py-2 text-ui text-foreground" data-testid="digest-hidden-chars">
          This definition holds invisible or direction-changing characters, shown below as <code className="font-mono">{"<U+…>"}</code>. They can make
          it read differently from what runs: check those lines before granting.
        </p>
      )}

      {preview.unavailableReason && (
        <p role="alert" className="rounded-md border border-border px-3 py-2 text-ui text-foreground" data-testid="digest-unavailable">
          {unavailableMessage(preview.unavailableReason)}
        </p>
      )}

      <section aria-labelledby="digest-review-steps" className="space-y-2">
        <h3 id="digest-review-steps" className="text-ui font-medium text-foreground">
          Steps that use {connectionName}
        </h3>
        {allowedHosts === null && preview.references.some((r) => r.urlHosts.length > 0) && (
          <p className="text-meta text-muted-foreground" role="status">
            Checking each host against {connectionName}&apos;s allowed hosts…
          </p>
        )}
        {preview.references.length === 0 ? (
          <p className="text-ui text-muted-foreground">
            No step names {connectionName}. A grant still lets any step of this version use it.
          </p>
        ) : (
          <ul className="space-y-1.5" aria-label={`Steps that use ${connectionName}`}>
            {preview.references.map((ref) => (
              <li key={`${ref.workflowRef}/${ref.nodeId}`} className="flex flex-wrap items-center gap-x-2 gap-y-1 text-ui" data-testid={`digest-ref-${ref.nodeId}`}>
                <code className="font-mono text-code text-foreground">
                  <Reveal text={ref.nodeId} />
                </code>
                <span className="text-muted-foreground">{kindLabel(ref.nodeKind)}</span>
                {ref.workflowRef && ref.workflowRef !== rootRef && <span className="text-meta text-muted-foreground">
                    in <Reveal text={ref.workflowRef} />
                  </span>}
                {ref.line > 0 && <span className="text-meta text-muted-foreground">line {ref.line}</span>}
                {ref.mayName && (
                  <span className="rounded-full border border-warning-border px-2 py-0.5 text-meta text-warning-ink" data-testid={`digest-may-name-${ref.nodeId}`}>
                    may use {connectionName} (chosen at run time)
                  </span>
                )}
                <span className="flex flex-wrap gap-1">
                  {isModelChosen(ref) ? (
                    <ModelChosenHosts allowedHosts={allowedHosts} />
                  ) : ref.urlHosts.length === 0 ? (
                    <span className="text-meta text-muted-foreground">URL built at run time</span>
                  ) : (
                    ref.urlHosts.map((host) => <HostChip key={host} host={host} allowed={hostAllowed(host, allowedHosts)} />)
                  )}
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section aria-labelledby="digest-review-yaml" className="space-y-2">
        <h3 id="digest-review-yaml" className="text-ui font-medium text-foreground">
          {preview.definitions.length > 1 ? "Definitions" : "Definition"}
        </h3>
        {preview.definitions.map((definition, i) => (
          <DefinitionView
            key={definition.workflowRef || `root-${i}`}
            definition={definition}
            open={definitionsOpen?.open[i] ?? definitionOpens(preview.definitions, i)}
            onToggle={definitionsOpen ? (open) => definitionsOpen.toggle(i, open) : undefined}
            connectionName={connectionName}
            allowedHosts={allowedHosts}
            single={preview.definitions.length === 1}
            testId={i === 0 ? "digest-yaml" : `digest-yaml-${definition.workflowRef}`}
          />
        ))}
      </section>

      {preview.presetsCovered && <PresetsView presets={preview.presets} />}
    </div>
  );
}

/** The project presets the digest covers: an edit to any of them is a new version, so a new grant. */
function PresetsView({ presets }: { presets: readonly PresetDigest[] }) {
  return (
    <section aria-labelledby="digest-review-presets" className="space-y-2" data-testid="digest-presets">
      <h3 id="digest-review-presets" className="text-ui font-medium text-foreground">
        Presets
      </h3>
      <p className="text-meta text-muted-foreground">
        A step chooses a project preset at run time, so the version covers {presets.length === 0 ? "the project's presets (it has none)" : "these presets"}: editing one
        needs a new grant.
      </p>
      {presets.length > 0 && (
        <ul className="space-y-1.5" aria-label="Presets the version covers">
          {presets.map((preset) => (
            <li key={preset.name} data-testid={`digest-preset-${preset.name}`}>
              {preset.yaml ? (
                <details className="space-y-2">
                  <summary className="cursor-pointer text-ui text-foreground">
                    <PresetName preset={preset} />
                  </summary>
                  <div className="max-h-64 overflow-y-auto rounded-md border border-border bg-background" tabIndex={0} aria-label={`Definition of preset ${preset.name}`}>
                    <pre className="whitespace-pre-wrap px-3 py-2 font-mono text-code text-foreground [overflow-wrap:anywhere]">{revealHidden(preset.yaml)}</pre>
                  </div>
                </details>
              ) : (
                <span className="text-ui text-foreground">
                  <PresetName preset={preset} />
                </span>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

function PresetName({ preset }: { preset: PresetDigest }) {
  return (
    <>
      <span className="font-mono text-code">{revealHidden(preset.name)}</span>
      {preset.contentHash && (
        <code className="ml-2 font-mono text-meta text-muted-foreground" title={preset.contentHash}>
          {shortDigest(preset.contentHash)}
        </code>
      )}
    </>
  );
}

/** One definition, its referenced steps highlighted; collapsible when the digest covers several. */
function DefinitionView({
  definition,
  open,
  onToggle,
  connectionName,
  allowedHosts,
  single,
  testId,
}: {
  definition: WorkflowDefinition;
  open: boolean;
  onToggle?: (open: boolean) => void;
  connectionName: string;
  allowedHosts: readonly string[] | null;
  single: boolean;
  /** The root's is "digest-yaml"; each workflow it runs, "digest-yaml-<ref>". */
  testId: string;
}) {
  const marked = useMemo(() => highlightedLines(definition.yaml, definition.references), [definition]);
  const starts = useMemo(() => new Map(definition.references.filter((r) => r.line > 0).map((r) => [r.line, r])), [definition]);
  const lines = definition.yaml.split("\n");
  const body = (
    <div className="max-h-96 overflow-y-auto rounded-md border border-border bg-background" tabIndex={0} aria-label={`Definition of ${definition.label || definition.workflowRef || "the workflow"}`}>
      {/* Long lines wrap rather than scroll sideways, so nothing on a line (or its note) is ever cut off. */}
      <pre className="py-2 font-mono text-code" data-testid={testId}>
        {lines.map((line, i) => {
          const ref = marked.get(i + 1);
          const start = starts.get(i + 1);
          const maybe = !!ref?.mayName;
          return (
            <div
              key={i}
              className={cn(ref && (maybe ? "bg-warning/10" : "bg-primary/10"))}
              data-highlighted={ref ? (maybe ? "may" : "true") : undefined}
            >
              <div className="flex gap-3 pr-3">
                <span
                  className={cn("w-10 shrink-0 select-none pr-1 text-right tabular-nums", ref ? (maybe ? "text-warning-ink" : "text-primary-ink") : "text-muted-foreground")}
                  aria-hidden="true"
                >
                  {i + 1}
                </span>
                <span className="min-w-0 whitespace-pre-wrap text-foreground [overflow-wrap:anywhere]">{line ? revealHidden(line) : " "}</span>
              </div>
              {start && (
                <p
                  className={cn(
                    "select-none whitespace-normal pb-1 pl-[4.25rem] pr-3 font-sans text-meta [overflow-wrap:anywhere]",
                    start.mayName ? "text-warning-ink" : "text-primary-ink",
                  )}
                  data-testid={`digest-note-${start.nodeId}`}
                >
                  {start.mayName ? `may use ${connectionName} (chosen at run time)` : `uses ${connectionName}`}
                  {isModelChosen(start)
                    ? <> → the model picks each URL; only {allowedHosts && allowedHosts.length > 0 ? <Reveal text={allowedHosts.join(", ")} /> : "an allowed host"} can receive it</>
                    : start.urlHosts.length > 0
                      ? <> → <Reveal text={start.urlHosts.join(", ")} /></>
                      : ""}
                </p>
              )}
            </div>
          );
        })}
      </pre>
    </div>
  );
  if (single) return body;
  return (
    <details open={open} onToggle={(e) => onToggle?.(e.currentTarget.open)} className="space-y-2" data-testid={`digest-definition-${definition.workflowRef || "root"}`}>
      <summary className="cursor-pointer text-ui text-foreground">
        <Reveal text={definition.label || definition.workflowRef || "Workflow"} />
        {definition.path && definition.path !== definition.label && (
          <span className="ml-2 font-mono text-meta text-muted-foreground">
            <Reveal text={definition.path} />
          </span>
        )}
        <span className="ml-2 text-meta text-muted-foreground">
          {definition.references.length === 1 ? "1 step uses it" : `${definition.references.length} steps use it`}
        </span>
      </summary>
      {body}
    </details>
  );
}

/** An LLM step: the model picks its URLs at run time, so it names no host of its own. */
export function isModelChosen(ref: ConnectionReference): boolean {
  return ref.nodeKind === "call_llm" && ref.urlHosts.length === 0;
}

/** Where an LLM step's model may send the credential: the connection's allowed hosts, and nowhere else. */
function ModelChosenHosts({ allowedHosts }: { allowedHosts: readonly string[] | null }) {
  return (
    <span className="inline-flex flex-wrap items-center gap-1" data-testid="model-chosen-hosts">
      <span className="text-meta text-muted-foreground">model picks the URL, to</span>
      {allowedHosts && allowedHosts.length > 0 ? (
        allowedHosts.map((host) => <HostChip key={host} host={host} allowed={true} />)
      ) : (
        <span className="text-meta text-muted-foreground">any allowed host</span>
      )}
    </span>
  );
}

/** The steps the platform would refuse at run time: each names a host outside the allowed list (unknown list: none). */
export function refusedSteps(references: readonly ConnectionReference[], allowedHosts: readonly string[] | null): { steps: number; hosts: string[] } {
  if (allowedHosts === null) return { steps: 0, hosts: [] };
  const hosts: string[] = [];
  let steps = 0;
  for (const ref of references) {
    const refused = ref.urlHosts.filter((host) => hostAllowed(host, allowedHosts) === false);
    if (refused.length === 0) continue;
    steps += 1;
    for (const host of refused) if (!hosts.includes(host)) hosts.push(host);
  }
  return { steps, hosts };
}

const listOf = (items: readonly string[]) =>
  items.length <= 1 ? (items[0] ?? "") : `${items.slice(0, -1).join(", ")} and ${items[items.length - 1]}`;

/** The one line the grant and approve dialogs show above their buttons; null when no step would be refused. */
export function refusedStepsMessage(references: readonly ConnectionReference[], allowedHosts: readonly string[] | null, connectionName: string): string | null {
  const { steps, hosts } = refusedSteps(references, allowedHosts);
  if (steps === 0) return null;
  const one = hosts.length === 1;
  return (
    `${steps === 1 ? "1 step" : `${steps} steps`} would be refused at run time: ${listOf(hosts)} ${one ? "isn't an allowed host" : "aren't allowed hosts"} for ${connectionName}. ` +
    `Granting is still safe; fix the workflow, or use a connection that allows ${one ? "that host" : "those hosts"}.`
  );
}

/** At most this many definitions all open; past it, the root and the ones with a step that uses the connection. */
const OPEN_ALL_DEFINITIONS = 3;

/**
 * Whether the i-th definition opens. A few all open, so nothing the grant
 * covers is out of sight; many open the root and every one with a step that
 * uses the connection (those are the lines to read), and the footer counts the
 * rest (collapsedDefinitionsMessage).
 */
export function definitionOpens(definitions: readonly { references: readonly unknown[] }[], i: number): boolean {
  return definitions.length <= OPEN_ALL_DEFINITIONS || i === 0 || (definitions[i]?.references.length ?? 0) > 0;
}

/** Which of a review's definitions are open, and how to open or close one. */
export interface DefinitionsOpen {
  open: readonly boolean[];
  toggle: (i: number, open: boolean) => void;
  /** How many are closed now. */
  collapsed: number;
}

/**
 * The open state of a review's definitions: definitionOpens at first, then as
 * the admin opens and closes them, so the footer's count follows. A preview of
 * other definitions (another workflow, or a new version that runs others)
 * starts from the defaults again.
 */
export function useDefinitionsOpen(definitions: readonly { workflowRef: string; references: readonly unknown[] }[] | undefined): DefinitionsOpen {
  const key = definitions ? definitions.map((d) => d.workflowRef).join("\n") : "";
  const [state, setState] = useState<{ key: string; open: boolean[] } | null>(null);
  const open = state && state.key === key ? state.open : (definitions ?? []).map((_, i) => definitionOpens(definitions!, i));
  return {
    open,
    toggle: (i, value) => {
      if (open[i] === value) return;
      setState({ key, open: open.map((o, j) => (j === i ? value : o)) });
    },
    collapsed: open.filter((o) => !o).length,
  };
}

/** "N more definitions collapsed — the version covers them", when some are; for the footer, next to the button that binds them. */
export function collapsedDefinitionsMessage(collapsed: number): string | null {
  if (collapsed === 0) return null;
  return `${collapsed} more ${collapsed === 1 ? "definition" : "definitions"} collapsed — the version covers them`;
}

/**
 * The dialogs' footer: the refused-steps line, when there is one, directly
 * above the buttons, and under it how many definitions the review left
 * collapsed. Both inform and never block: the platform refuses those requests
 * whatever is granted, and a collapsed definition opens on a click.
 */
export function ReviewFooter({ warning, note, children }: { warning: string | null; note?: string | null; children: ReactNode }) {
  return (
    <div className="w-full space-y-3">
      {warning && (
        <p role="status" className="text-ui text-warning-ink" data-testid="refused-steps-warning">
          {warning}
        </p>
      )}
      {note && (
        <p className="text-meta text-muted-foreground" data-testid="collapsed-definitions">
          {note}
        </p>
      )}
      <div className="flex flex-wrap items-center justify-end gap-3">{children}</div>
    </div>
  );
}

function HostChip({ host, allowed }: { host: string; allowed: boolean | null }) {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-meta [overflow-wrap:anywhere]",
        allowed === false ? "border-warning-border text-warning-ink" : "border-border text-foreground",
      )}
      title={allowed === false ? "Not one of this connection's allowed hosts: the credential is never sent there" : undefined}
      data-allowed={allowed === null ? "unknown" : String(allowed)}
    >
      <Reveal text={host} />
      {allowed === false && <span className="font-sans">· not allowed</span>}
    </span>
  );
}
