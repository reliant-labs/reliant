// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack's MlEarlyAccessService handlers: every rpc of the service,
 * answered on the WIRE from the ML fixture world (model/ml/). Each rpc asks
 * every domain (model/ml/index.ts ML_DOMAINS):
 *
 *   - an entity read takes the first domain's answer; an entity nobody knows
 *     is NotFound (a hand-edited URL), never a made-up row;
 *   - a subject-keyed read (model/ml/domain.ts MERGED_METHODS) merges every
 *     domain's answer, concatenating their lists;
 *   - a list read nobody answers is an empty list.
 *
 * Every one is a read the proto declares NO_SIDE_EFFECTS, so the transport's
 * read-only guard passes them as it is. A read naming another org or project
 * is answered empty (scope.ts).
 */

import { create, type DescMethod } from "@bufbuild/protobuf";

import { Code, ConnectError } from "@connectrpc/connect";

import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { ML_DOMAINS, MERGED_METHODS, type MlDomain, type MlMethodName } from "../model/ml/index";
import { ML_PROJECT } from "../model/ml/world";

import { demoNow } from "../shopStory";

import { withMessageRequests } from "./defaults";

import { DEMO_SCOPE, scopedToDemo, type PackScope } from "./scope";

import {
  GetMlMachinesResponseSchema,
  GetMlStackResponseSchema,
  ListMlFindingsResponseSchema,
  ListMlInferenceServicesResponseSchema,
  ListMlModelsResponseSchema,
  ListMlRunsResponseSchema,
  type GetMlMachinesRequest,
  type GetMlStackRequest,
  type ListMlFindingsRequest,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { shopMlAnswers } from "../model/ml";




/** The RPCs served here: every method of MlEarlyAccessService, by its full name. */
export const ML_RPCS: Readonly<Record<MlMethodName, string>> = Object.fromEntries(
  MlEarlyAccessService.methods.map((m) => [m.localName, `${MlEarlyAccessService.typeName}/${m.name}`]),
) as Record<MlMethodName, string>;

/** Concatenates the domains' lists; for anything else the first answer wins. */
export function mergeAnswers(answers: readonly Record<string, unknown>[]): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const answer of answers) {
    for (const [key, value] of Object.entries(answer)) {
      if (Array.isArray(value)) out[key] = [...((out[key] as unknown[] | undefined) ?? []), ...value];
      else if (!(key in out) && value !== undefined) out[key] = value;
    }
  }
  return out;
}

/** An entity read: answering nothing is NotFound. Org-level reads (GetMlFleet, GetMlStack, GetMlQueues), lineage (an empty graph) and lists are not. */
const isEntityRead = (m: DescMethod) => m.name.startsWith("Get") && !["GetMlFleet", "GetMlStack", "GetMlQueues", "GetMlLineage"].includes(m.name);

/** Answers `method` from `domains`. Exported for the world's tests. */
export function answerMl(method: DescMethod, req: unknown, now: () => number, domains: readonly MlDomain[] = ML_DOMAINS) {
  const name = method.localName as MlMethodName;
  const answers: Record<string, unknown>[] = [];
  for (const domain of domains) {
    const fn = domain[name] as ((r: unknown, n: () => number) => Record<string, unknown> | undefined) | undefined;
    const answer = fn?.(req, now);
    if (answer) {
      answers.push(answer);
      if (!MERGED_METHODS.has(name)) break;
    }
  }
  if (answers.length === 0 && isEntityRead(method)) throw new ConnectError(`${method.name}: no such entity in the demo`, Code.NotFound);
  return create(method.output, mergeAnswers(answers) as never);
}

/** Each `project` field in `message` that names `from`, renamed `to` (a message's own fields and its lists, recursively). */
function renameProject<T>(message: T, from: string, to: string): T {
  if (Array.isArray(message)) {
    for (const item of message) renameProject(item, from, to);
  } else if (message && typeof message === "object" && !(message instanceof Uint8Array)) {
    const record = message as Record<string, unknown>;
    for (const [key, value] of Object.entries(record)) {
      if (key === "project" && value === from) record[key] = to;
      else if (value && typeof value === "object") renameProject(value, from, to);
    }
  }
  return message;
}

/**
 * The pack's MlEarlyAccessService handlers. The world is written for the demo's
 * app (ML_PROJECT, `shop`); for another app (the forge tour's sample) a read
 * naming the pack's app asks the world for its own, and the answer names the
 * pack's app back, as every other handler of the pack answers for `scope.app`.
 */
export function mlHandlers(now: () => number = demoNow, scope: PackScope = DEMO_SCOPE): MockHandlers {
  const handlers: MockHandlers = {};
  for (const method of MlEarlyAccessService.methods) {
    handlers[`${MlEarlyAccessService.typeName}/${method.name}`] = (req: unknown) => {
      if (scope.app === ML_PROJECT) return answerMl(method, req, now);
      const asked = req as { project?: string };
      const ownReq = asked.project === scope.app ? { ...asked, project: ML_PROJECT } : req;
      return renameProject(answerMl(method, ownReq, now), ML_PROJECT, scope.app);
    };
  }
  return withMessageRequests(scopedToDemo(handlers, [MlEarlyAccessService], scope), [MlEarlyAccessService]);
}



const rpc = (method: string) => `${MlEarlyAccessService.typeName}/${method}`;

/** The RPCs served here: every read of MlEarlyAccessService. */
const LEGACY_ML_RPCS = {
  getMlMachines: rpc("GetMlMachines"),
  getMlStack: rpc("GetMlStack"),
  listMlFindings: rpc("ListMlFindings"),
  listMlRuns: rpc("ListMlRuns"),
  listMlModels: rpc("ListMlModels"),
  listMlInferenceServices: rpc("ListMlInferenceServices"),
} as const;

export function legacyMlHandlers(now: () => number = demoNow, scope: PackScope = DEMO_SCOPE): MockHandlers {
  const answers = shopMlAnswers(scope.app, now);
  const handlers: MockHandlers = {
    [LEGACY_ML_RPCS.getMlMachines]: (req: GetMlMachinesRequest) => create(GetMlMachinesResponseSchema, answers.machines(req.clusterId || undefined)),
    [LEGACY_ML_RPCS.getMlStack]: (req: GetMlStackRequest) => create(GetMlStackResponseSchema, answers.stack(req.clusterId || undefined)),
    [LEGACY_ML_RPCS.listMlFindings]: (req: ListMlFindingsRequest) => create(ListMlFindingsResponseSchema, answers.findings(req.clusterId || undefined)),
    // `project` is a scope selector: another app's is answered empty before these run, and every answer is the pack's app.
    [LEGACY_ML_RPCS.listMlRuns]: () => create(ListMlRunsResponseSchema, answers.runs()),
    [LEGACY_ML_RPCS.listMlModels]: () => create(ListMlModelsResponseSchema, answers.models()),
    [LEGACY_ML_RPCS.listMlInferenceServices]: () => create(ListMlInferenceServicesResponseSchema, answers.inference()),
  };
  return withMessageRequests(scopedToDemo(handlers, [MlEarlyAccessService], scope), [MlEarlyAccessService]);
}
