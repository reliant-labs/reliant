import { create } from "@bufbuild/protobuf";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { RunNodeExecutionSchema } from "@/gen/reliant/v1/run_pb";
import { RunNodeList, RunNodes } from "../RunNodes";

const query = vi.hoisted(() => ({ isLoading: false, isError: false, data: undefined as unknown, refetch: vi.fn() }));
const hook = vi.hoisted(() => ({ options: undefined as any }));
vi.mock("@/hooks/run-service-hooks_gen", () => ({ useGetRun: (_req: unknown, options: unknown) => { hook.options = options; return query; } }));

describe("run node diagnostics", () => {
 it("stops polling a stopped run", () => {
  render(<RunNodes workflowId="root" />);
  expect(hook.options.refetchInterval({ state: { data: { run: { state: 3 } } } })).toBe(false);
  expect(hook.options.refetchInterval({ state: { data: { run: { state: 2 } } } })).toBe(5000);
 });
 it("shows failed command details and keeps repeated attempts separate", () => {
  render(<RunNodeList truncated nodes={[
   create(RunNodeExecutionSchema, { id: "a", nodeId: "gate", workflowId: "root", status: "failed", attempt: 1, durationMs: 25n, exitCode: 2, error: "compile failed", stdoutTail: "building", stderrTail: "token=[REDACTED]" }),
   create(RunNodeExecutionSchema, { id: "b", nodeId: "review", status: "skipped" }),
   create(RunNodeExecutionSchema, { id: "c", nodeId: "gate", status: "completed", attempt: 2 }),
  ]} />);
  expect(screen.getByText("compile failed")).toBeInTheDocument();
  expect(screen.getByText("25 ms")).toBeInTheDocument();
  expect(screen.getByText("exit 2")).toBeInTheDocument();
  expect(screen.getByText("building")).toBeInTheDocument();
  expect(screen.getByText("token=[REDACTED]")).toBeInTheDocument();
  expect(screen.getByText("skipped")).toBeInTheDocument();
  expect(screen.getAllByText("gate")).toHaveLength(2);
  expect(screen.getByText(/Older node attempts omitted/)).toBeInTheDocument();
 });
 it("shows what a step's and the run's commands used, and what is not counted", () => {
  const usage = { $typeName: "reliant.v1.CommandUsage", cpuMs: 185000n, peakMemoryBytes: 2_100_000_000n, writtenBytes: 53_000_000_000n };
  query.data = { run: { state: 3 }, nodesTruncated: false, usage, nodes: [
   create(RunNodeExecutionSchema, { id: "a", nodeId: "gate", status: "completed", usage: { cpuMs: 400n } }),
   create(RunNodeExecutionSchema, { id: "b", nodeId: "review", status: "completed" }),
  ] };
  render(<RunNodes workflowId="root" />);
  const total = screen.getByTestId("run-command-usage");
  expect(total).toHaveTextContent("Commands used 3m 5s CPU · 2.1 GB peak memory · 53 GB written");
  expect(total).toHaveTextContent("Processes that kept running after their command ended, and containers, are not counted");
  expect(total).toHaveTextContent("also to files deleted before they reached the disk, so the disk may have written less");
  expect(total).toHaveTextContent("including files it had cached");
  expect(total).toHaveTextContent("Background commands count in this total once they end, not under a step");
  // A figure the machine did not give is left out, never shown as 0.
  expect(screen.getByText("0.4s CPU").closest("summary")).toHaveTextContent("gate");
  expect(screen.getAllByText(/ CPU/)).toHaveLength(2);
  query.data = undefined;
 });
 it("has an honest empty state", () => {
  render(<RunNodeList truncated={false} nodes={[]} />);
  expect(screen.getByText("No recorded node executions yet.")).toBeInTheDocument();
 });
 // Bugs fe84af3c / eef49267: a run that failed before its first node showed
 // only "failed" and an empty node list. The reason recorded on the run is shown.
 it("says why a run failed before its first node", () => {
  query.data = { run: { state: 3, failureDetail: "workflow input validation failed: input 'asap' expects boolean, got string \"true\"" }, nodes: [], nodesTruncated: false };
  render(<RunNodes workflowId="root" />);
  expect(screen.getByRole("alert")).toHaveTextContent("Why the run failed");
  expect(screen.getByRole("alert")).toHaveTextContent("input 'asap' expects boolean");
  expect(screen.getByText("No node ran: the run failed before its first node.")).toBeInTheDocument();
  query.data = undefined;
 });
 it("shows what the run read from its activation's carry and what it saved", () => {
  query.data = { run: { state: 3 }, nodes: [], nodesTruncated: false, carry: { triggerId: "t1", outcome: "saved", revisionIn: 3n, revisionOut: 4n, carryIn: { weeks_in_exit: 1 }, carryOut: { weeks_in_exit: 2 }, note: "" } };
  render(<RunNodes workflowId="root" />);
  const carry = screen.getByTestId("run-carry");
  expect(carry).toHaveTextContent("Saved for the next run (revision 4)");
  expect(carry).toHaveTextContent("Read (revision 3)");
  expect(carry).toHaveTextContent('"weeks_in_exit": 1');
  expect(carry).toHaveTextContent('"weeks_in_exit": 2');
  query.data = undefined;
 });
 it("says why a run's carry was not saved", () => {
  query.data = { run: { state: 3 }, nodes: [], nodesTruncated: false, carry: { triggerId: "t1", outcome: "conflict", revisionIn: 3n, revisionOut: 0n, note: "not saved: another run of this activation saved its carry first" } };
  render(<RunNodes workflowId="root" />);
  expect(screen.getByTestId("run-carry")).toHaveTextContent("Not saved: another run saved first");
  expect(screen.getByTestId("run-carry")).toHaveTextContent("Nothing: the activation's first run, or after a reset");
  query.data = undefined;
 });
 it("surfaces a read failure instead of calling it an empty run", () => {
  query.isError = true;
  render(<RunNodes workflowId="root" />);
  expect(screen.getByRole("alert")).toHaveTextContent("Could not load node executions");
  query.isError = false;
 });
});
