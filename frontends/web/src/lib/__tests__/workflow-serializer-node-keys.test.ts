// @vitest-environment node
import { describe, it, expect } from "vitest";
import * as yaml from "js-yaml";
import { serializeWorkflowToYAML, deserializeWorkflowFromYAML } from "../workflow-serializer";
import type { Workflow } from "../../types/workflow";

/**
 * The node base keys every node kind may carry, and the workflow's observe
 * defaults, survive a load and a save: daemon, outcome, tolerate_failure and
 * observe were dropped before, so a definition opened in the builder lost them.
 */

const definition = `
name: rc-train
observe:
  metrics:
    - name: node.duration
      kind: histogram
      unit: ms
      value: "{{ node.duration_ms }}"
      attributes:
        node_type: "{{ node.type }}"
nodes:
  - id: land
    type: run
    command: ./land.sh
    daemon:
      pool: gate
    tolerate_failure: true
    observe:
      attributes:
        exit: "{{ output.exit_code }}"
      events:
        - name: decision
          when: output.exit_code == 0
          each: "{{ output.stdout.split('\\\\n') }}"
          attributes:
            name: land
            value: "{{ item.split(' ')[2] }}"
      metrics:
        - name: github.api.calls
          kind: counter
          unit: "{call}"
          value: "{{ 14 }}"
          attributes:
            identity: bot
  - id: fail
    type: run
    command: exit 1
    daemon: cloud
    outcome: failure
  - id: named
    type: run
    command: "true"
    daemon: my-mac
    preflight: true
  - id: checked
    type: run
    command: "true"
    preflight:
      tools: [go, task]
      min_free_disk: 10GiB
      max_load: 2.5
      allow_root: true
      max_machines: 2
  - id: dynamic
    type: run
    command: "true"
    daemon: "{{ inputs.machine }}"
  - id: labelled
    type: run
    command: "true"
    daemon:
      labels:
        gpu: "true"
entry:
  - land
`;

function roundTrip(source: string): Record<string, any> {
  return yaml.load(serializeWorkflowToYAML(deserializeWorkflowFromYAML(source))) as Record<string, any>;
}

describe("workflow serializer: node base keys", () => {
  const original = yaml.load(definition) as Record<string, any>;
  const saved = roundTrip(definition);
  const node = (id: string) => saved.nodes.find((n: { id: string }) => n.id === id);
  const originalNode = (id: string) => original.nodes.find((n: { id: string }) => n.id === id);

  it("keeps observe on a node and on the workflow", () => {
    expect(node("land").observe).toEqual(originalNode("land").observe);
    expect(saved.observe).toEqual(original.observe);
  });

  it("keeps tolerate_failure and outcome", () => {
    expect(node("land").tolerate_failure).toBe(true);
    expect(node("fail").outcome).toBe("failure");
    expect(node("fail")).not.toHaveProperty("tolerate_failure");
    expect(node("land")).not.toHaveProperty("outcome");
  });

  it("keeps preflight, true or its overrides", () => {
    expect(node("named").preflight).toBe(true);
    expect(node("checked").preflight).toEqual(originalNode("checked").preflight);
    expect(node("land")).not.toHaveProperty("preflight");
  });

  it("keeps every daemon form", () => {
    expect(node("land").daemon).toEqual({ pool: "gate" });
    expect(node("fail").daemon).toBe("cloud");
    expect(node("named").daemon).toBe("my-mac");
    expect(node("dynamic").daemon).toBe("{{ inputs.machine }}");
    expect(node("labelled").daemon).toEqual({ labels: { gpu: "true" } });
  });

  it.each(["", "{{ inputs.machine }}", "local", " "])("preserves the daemon expression scalar %j", (expression) => {
    const workflow: Workflow = {
      name: "expression",
      nodes: [{ id: "run", type: "run", daemon: { value: { case: "expr", value: expression } } }],
    };
    const written = yaml.load(serializeWorkflowToYAML(workflow)) as Record<string, any>;
    expect(written.nodes[0]).toHaveProperty("daemon", expression);
  });

  it("is stable: a second save writes what the first did", () => {
    const again = yaml.load(serializeWorkflowToYAML(deserializeWorkflowFromYAML(yaml.dump(saved))));
    expect(again).toEqual(saved);
  });

  it("writes a node built in the builder", () => {
    const workflow: Workflow = {
      name: "built",
      nodes: [
        {
          id: "review",
          type: "call_llm",
          tolerateFailure: true,
          outcome: "success",
          daemon: { value: { case: "literal", value: { type: "local" } } },
          observe: {
            events: [{ name: "decision", attributes: { name: "review_verdict", value: "{{ output.label }}" } }],
          },
        },
      ],
      entry: ["review"],
    };
    const written = yaml.load(serializeWorkflowToYAML(workflow)) as Record<string, any>;
    expect(written.nodes[0]).toMatchObject({
      id: "review",
      daemon: "local",
      outcome: "success",
      tolerate_failure: true,
      observe: { events: [{ name: "decision", attributes: { name: "review_verdict", value: "{{ output.label }}" } }] },
    });
    expect(written).not.toHaveProperty("observe");
  });

  it("keeps a workflow node's propagate_outcome, and writes it only when set", () => {
    const written = roundTrip(
      "name: wrap\nnodes:\n  - id: release\n    type: workflow\n    ref: project://release\n    propagate_outcome: true\n  - id: other\n    type: workflow\n    ref: project://other\n",
    );
    expect(written.nodes[0].propagate_outcome).toBe(true);
    expect(written.nodes[1]).not.toHaveProperty("propagate_outcome");
  });

  it("keeps a loop node's propagate_outcome, and writes it only when set", () => {
    const written = roundTrip(
      "name: wrap\nnodes:\n  - id: each\n    type: loop\n    while: 'iter.iteration < 3'\n    propagate_outcome: true\n    inline:\n      entry: [a]\n      nodes:\n        - id: a\n          type: run\n          command: 'true'\n  - id: other\n    type: loop\n    while: 'iter.iteration < 3'\n    inline:\n      entry: [b]\n      nodes:\n        - id: b\n          type: run\n          command: 'true'\n",
    );
    expect(written.nodes[0].propagate_outcome).toBe(true);
    expect(written.nodes[1]).not.toHaveProperty("propagate_outcome");
  });

  it("keeps a loop node's budget, templates and numbers alike, and writes it only when set", () => {
    const written = roundTrip(
      "name: wrap\nnodes:\n  - id: each\n    type: loop\n    while: 'iter.iteration < 3'\n    budget:\n      max_cost_usd: 2.5\n      max_minutes: '{{ inputs.minutes }}'\n      max_tool_calls: 40\n    inline:\n      entry: [a]\n      nodes:\n        - id: a\n          type: run\n          command: 'true'\n  - id: other\n    type: loop\n    while: 'iter.iteration < 3'\n    inline:\n      entry: [b]\n      nodes:\n        - id: b\n          type: run\n          command: 'true'\n",
    );
    expect(written.nodes[0].budget).toEqual({
      max_cost_usd: 2.5,
      max_minutes: "{{ inputs.minutes }}",
      max_tool_calls: 40,
    });
    expect(written.nodes[1]).not.toHaveProperty("budget");
  });

  it.each(["workflow", "loop"])("keeps a %s step's args, caps included, right or wrong", (type) => {
    const args = { prompt: "Fix it", max_cost_usd: 5, max_minutes: "{{ inputs.minutes }}", max_tool_call: 40, max_tool_calls: null };
    const written = roundTrip(yaml.dump({ name: "wrap", nodes: [{ id: "fix", type, ref: "builtin://agent", args }] }));
    expect(written.nodes[0].args).toEqual(args);
    expect(written.nodes[0]).not.toHaveProperty("inputs");
  });

  it("reads the inputs an older export wrote, and writes them as args", () => {
    const written = roundTrip(
      "name: wrap\nnodes:\n  - {id: old, type: workflow, ref: 'builtin://agent', inputs: {max_minutes: 7}}\n  - {id: plain, type: workflow, ref: 'builtin://agent'}\n",
    );
    expect(written.nodes[0].args).toEqual({ max_minutes: 7 });
    expect(written.nodes[1]).not.toHaveProperty("args");
  });

  it.each([["a list", [{ max_minutes: 5 }]], ["null", null], ["a string", "max_minutes"]])("refuses args that are %s", (_, args) => {
    const source = yaml.dump({ name: "wrap", nodes: [{ id: "fix", type: "workflow", ref: "builtin://agent", args }] });
    expect(() => deserializeWorkflowFromYAML(source)).toThrow("Node fix: args must be a mapping");
  });

  // Dropped, or moved into args, a misspelled budget would get past the server's check.
  it("keeps a key a loop does not have where it was written", () => {
    const written = roundTrip(
      "name: wrap\nnodes:\n  - id: each\n    type: loop\n    while: 'iter.iteration < 3'\n    budgets: {max_minutes: 5}\n    max_cost_usd: 2\n    args: {topic: bugs}\n    inline: {entry: [a], nodes: [{id: a, type: run, command: 'true'}]}\n",
    );
    expect(written.nodes[0]).toMatchObject({ budgets: { max_minutes: 5 }, max_cost_usd: 2, args: { topic: "bugs" } });
  });

  it("keeps a run node's stall_watchdog, and writes it only when set", () => {
    const written = roundTrip(
      "name: leased\nnodes:\n  - id: heartbeat\n    type: run\n    stall_watchdog: ignore\n    command: beat\n  - id: work\n    type: run\n    command: 'true'\n",
    );
    expect(written.nodes[0].stall_watchdog).toBe("ignore");
    expect(written.nodes[1]).not.toHaveProperty("stall_watchdog");
  });

  it("writes nothing for a node that sets none of them", () => {
    const written = roundTrip("name: bare\nnodes:\n  - id: a\n    type: run\n    command: 'true'\n");
    for (const key of ["daemon", "outcome", "tolerate_failure", "observe", "preflight"]) {
      expect(written.nodes[0]).not.toHaveProperty(key);
    }
  });
});
