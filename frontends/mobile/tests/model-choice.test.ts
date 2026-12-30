import { create } from "@bufbuild/protobuf";
import { expect, it } from "@jest/globals";
import { ModelInfoSchema } from "../src/gen/reliant/v1/catalog_pb";
import { modelChoice } from "../src/lib/model-choice";

it("keeps a direct local model available without a machine and preserves its endpoint pin", () => {
  const model = create(ModelInfoSchema, {
    id: "qwen@local",
    name: "Qwen",
    local: { endpointId: "e1", online: true },
  });
  expect(modelChoice(model, true)?.selector).toEqual({
    id: "qwen@local",
    providers: ["endpoint:e1"],
  });
});

it("omits offline local models and models that need a machine in no-machine projects", () => {
  const model = create(ModelInfoSchema, {
    id: "qwen@local",
    local: { daemonId: "d1", online: true },
  });
  expect(modelChoice(model, true)).toBeNull();
  expect(modelChoice(model, false)?.selector).toEqual({
    id: "qwen@local",
    providers: ["local:d1"],
  });
  model.local!.online = false;
  expect(modelChoice(model, false)).toBeNull();
});
