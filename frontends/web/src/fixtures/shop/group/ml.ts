// Copyright (c) 2026 Reliant Labs

/**
 * The group world's ml story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 * Every app tells the ML world (model/ml/) for itself; this cuts it to a
 * story per app, so the group's ML pages show three apps' objects:
 *
 *   shop     everything (the one-app baseline): support-assistant and the reranker
 *   billing  the LR sweep (experiment support-assistant-8b, runs t1–t4) and
 *            the release-gate-lite eval suite with its eval runs
 *   search   the reranker: its experiment, nightly run, model and service
 *
 * Their names collide with shop's on purpose (the console shows `app/name`
 * there). The fleet, queues, findings and stack are the ORG's GPUs, one
 * fleet whichever app asks: shop answers them, the others add nothing. Every
 * object a non-shop app answers names its own app as its `project`.
 */

import { create, isMessage, type DescMessage, type Message } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import type { FixturePack } from "../../transport";
import { EVAL_SUITES, EXPERIMENTS, MODELS, RUNS, SERVICES } from "../model/ml/world";
import { groupTweak, type GroupApp } from "../multiApp";

export function overlays(_opts: { split: boolean }): FixturePack[] {
  return [];
}

const notShop = (app: GroupApp) => app.app !== "shop";

/** Every `project` string in `msg` that names shop, renamed to `app`, in place, at any depth. */
function ownProject(desc: DescMessage, msg: Message, app: string, depth = 0): void {
  if (depth > 10) return;
  const m = msg as unknown as Record<string, unknown>;
  for (const field of desc.fields) {
    if (field.oneof) continue;
    const value = m[field.localName];
    if (field.fieldKind === "scalar" && field.name === "project" && value === "shop") m[field.localName] = app;
    else if (field.fieldKind === "message" && isMessage(value)) ownProject(field.message, value, app, depth + 1);
    else if (field.fieldKind === "list" && field.listKind === "message" && Array.isArray(value)) for (const item of value) if (isMessage(item)) ownProject(field.message, item, app, depth + 1);
  }
}

for (const method of MlEarlyAccessService.methods) {
  groupTweak(MlEarlyAccessService, method.name, (app, answer) => (ownProject(method.output, answer, app.app), answer), notShop);
}

// The org's GPUs: one fleet, answered once (by shop).
for (const name of ["GetMlFleet", "GetMlMachines", "GetMlStack", "GetMlQueues", "ListMlFindings", "ListMlFindingHistory"]) {
  const method = MlEarlyAccessService.methods.find((m) => m.name === name)!;
  groupTweak(MlEarlyAccessService, name, () => create(method.output), notShop);
}

/** What each non-shop app keeps of the ML world, by name (ids carry the app's prefix). */
const KEEP: Record<string, { experiments: string[]; runs: (name: string) => boolean; models: string[]; services: string[]; suites: string[] }> = {
  billing: { experiments: [EXPERIMENTS.support.name], runs: (name) => name.startsWith("llama-8b-support-lr-sweep"), models: [], services: [], suites: [EVAL_SUITES.lite.name] },
  search: { experiments: [EXPERIMENTS.reranker.name], runs: (name) => name === RUNS.reranker.name, models: [MODELS.reranker.name], services: [SERVICES.reranker.name], suites: [] },
};

/** Registers `cut` on `method` for the apps KEEP names. */
function keep<T>(method: string, list: string, kept: (app: (typeof KEEP)[string], item: T) => boolean) {
  groupTweak(
    MlEarlyAccessService,
    method,
    (app, answer) => {
      const story = KEEP[app.app]!;
      const res = answer as unknown as Record<string, T[]>;
      res[list] = (res[list] ?? []).filter((item) => kept(story, item));
      return answer;
    },
    (app) => !!KEEP[app.app],
  );
}

type Named = { name: string };
keep<Named>("ListMlExperiments", "experiments", (story, e) => story.experiments.includes(e.name));
keep<Named>("ListMlRuns", "runs", (story, r) => story.runs(r.name));
keep<Named>("ListMlModels", "models", (story, m) => story.models.includes(m.name));
keep<Named>("ListMlInferenceServices", "services", (story, s) => story.services.includes(s.name));
keep<Named>("ListMlEvalSuites", "suites", (story, s) => story.suites.includes(s.name));
keep<{ suiteId: string }>("ListMlEvalRuns", "evalRuns", (story, r) => story.suites.some((name) => Object.values(EVAL_SUITES).some((s) => s.name === name && r.suiteId.endsWith(s.id))));

// A run read by NAME reaches every app: one that does not keep it does not have it.
groupTweak(
  MlEarlyAccessService,
  "GetMlRun",
  (app, answer) => {
    const name = (answer as unknown as { run?: Named }).run?.name ?? "";
    if (!KEEP[app.app]!.runs(name)) throw new ConnectError(`GetMlRun: ${app.app} has no run ${name}`, Code.NotFound);
    return answer;
  },
  (app) => !!KEEP[app.app],
);
