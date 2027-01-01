/**
 * Renderer for the start_run and get_run tools.
 *
 * Both name a top-level run the agent started or read. Before this renderer
 * the run id appeared only inside the tool's text output, and a run an agent
 * started had no other way in from the UI (WORKFLOW_UI.md L1). The renderer's
 * job is to turn that id into a link to the run's page.
 *
 * The id is the run's chat id — the tools document `run_id` as "the run id
 * (chat id)" — which is exactly what /runs/$runId takes. A start_run's is read
 * from its result's text, the only part of a result a chat stores, and a
 * get_run's from its input, so that link exists while the call is in flight.
 */

import { memo } from "react";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Bot } from "lucide-react";

import type { ToolContentProps } from "./types";
import { ToolErrorText } from "./ToolErrorText";
import { formatErrorMessage } from "../../../lib/utils";
import { runPath } from "@/lib/paths";

interface RunToolResult {
  runId?: string;
  alreadyStarted?: boolean;
  title?: string;
  state?: string;
}

const RUN_ID = "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}";
const STARTED = new RegExp(`^Started run (${RUN_ID})\\. `);
const ATTACHED = new RegExp(`^This start was already done: the run is (${RUN_ID}) `);
const READ = new RegExp(`^Run (${RUN_ID}): (.*)\\nState: (\\w+)\\n`);
const ONLY_RUN_ID = new RegExp(`^${RUN_ID}$`);

/**
 * What a result's text says of the run (internal/llm/tools/start_run.go,
 * get_run.go). Read by the tools' exact names: another MCP server's tool is
 * mcp__<server>__start_run, and its text says nothing about Reliant's runs.
 */
export function runToolResult(toolName: string, content: string | undefined): RunToolResult {
  const said = content ?? "";
  if (toolName === "start_run") {
    const started = STARTED.exec(said);
    if (started) return { runId: started[1] };
    const attached = ATTACHED.exec(said);
    if (attached) return { runId: attached[1], alreadyStarted: true };
  } else if (toolName === "get_run") {
    const read = READ.exec(said);
    if (read) return { runId: read[1], title: read[2] === "(untitled)" ? undefined : read[2], state: read[3] };
  }
  return {};
}

/** The run a get_run call asked about, when that is a run id. */
function askedRunId(toolName: string, input: unknown): string | undefined {
  const id = toolName === "get_run" ? stringField(input, "run_id") : undefined;
  return id && ONLY_RUN_ID.test(id) ? id : undefined;
}

function stringField(input: unknown, key: string): string | undefined {
  if (!input || typeof input !== "object") return undefined;
  const value = (input as Record<string, unknown>)[key];
  return typeof value === "string" && value !== "" ? value : undefined;
}

function RunToolRendererComponent({ ctx }: ToolContentProps) {
  const { input, result } = ctx;
  const isStart = ctx.toolName.toLowerCase().endsWith("start_run");
  const isError = result?.is_error ?? false;
  const run = isError ? {} : runToolResult(ctx.toolName, result?.content);

  // The run is the owner's: a viewer of their shared chat can't open it.
  const runId = ctx.viewer ? undefined : run.runId || askedRunId(ctx.toolName, input);
  const title = run.title || stringField(input, "title");
  const workflow = stringField(input, "workflow");

  return (
    <div className="tool-content-run px-2 py-1.5 text-xs" data-testid="run-tool-renderer">
      <div className="flex min-w-0 items-center gap-2">
        <Bot className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 truncate">
          {title ? (
            <span className="font-medium text-foreground">{title}</span>
          ) : (
            <span className="text-muted-foreground">{isStart ? "New run" : "Run"}</span>
          )}
          {workflow && <span className="text-muted-foreground"> · {workflow}</span>}
          {run.state && (
            <>
              <span className="text-muted-foreground"> · </span>
              <span className="text-muted-foreground">{run.state}</span>
            </>
          )}
        </span>
        {runId && (
          <Link
            to={runPath(runId)}
            className="ml-auto inline-flex shrink-0 items-center gap-1 rounded-sm font-medium text-primary-ink hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            Open run
            <ArrowRight className="h-3 w-3" aria-hidden="true" />
          </Link>
        )}
      </div>
      {isStart && run.alreadyStarted && (
        <p className="mt-1 text-muted-foreground">
          This run was already started by an earlier attempt; nothing new was started.
        </p>
      )}
      {isError && result?.content && (
        <ToolErrorText className="mt-1 px-0 py-0">{formatErrorMessage(result.content)}</ToolErrorText>
      )}
    </div>
  );
}

export const RunToolRenderer = memo(RunToolRendererComponent);
