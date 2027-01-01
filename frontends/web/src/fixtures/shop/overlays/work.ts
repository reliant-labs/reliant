// Copyright (c) 2026 Reliant Labs

/**
 * `?fixtures=work`: Tasks granted to the shop user's org, with shop's tasks
 * and goals (../handlers/reliant/work.ts, writes in memory), and the agents
 * those tasks name among the project's workflows.
 */
import { create } from "@bufbuild/protobuf";

import { ListWorkflowsResponseSchema, WorkflowService, type ListWorkflowsResponse } from "@/gen/reliant/v1/workflow_pb";
import { WorkService } from "@/gen/reliant/v1/work_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { WORK_AGENTS } from "../data/work";
import { workHandlers, WORK_ANSWERS } from "../handlers/reliant/work";
import { workflowHandlers } from "../handlers/reliant/workflows";

const LIST_WORKFLOWS = `${WorkflowService.typeName}/ListWorkflows`;

export function workOverlay(): FixturePack {
  const base = workflowHandlers()[LIST_WORKFLOWS]!;
  return defineFixturePack({
    name: "work",
    scenario: {
      ...workHandlers(),
      [LIST_WORKFLOWS]: async (req: unknown) => {
        const listed = (await base(req)) as ListWorkflowsResponse;
        const agents = create(ListWorkflowsResponseSchema, {
          workflows: WORK_AGENTS.map((agent) => ({ name: agent.name, filename: agent.name, title: agent.title })),
        }).workflows;
        return { ...listed, workflows: [...listed.workflows, ...agents] };
      },
    },
    answers: WORK_ANSWERS,
    services: [WorkService],
  });
}
