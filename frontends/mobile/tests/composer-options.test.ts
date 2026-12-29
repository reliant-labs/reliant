import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "@jest/globals";
import { InputSchema } from "../src/gen/reliant/v1/workflow_v2_pb";
import { modelInputPath, modelOverride, selectedModelValue } from "../src/lib/composer-options";
import { ModelInfoSchema } from "../src/gen/reliant/v1/catalog_pb";

describe("composer model eligibility and payload", () => {
  it("does not offer a model without a workflow model input", () => {
    expect(modelInputPath(undefined)).toBeNull();
    expect(modelInputPath({ mode: create(InputSchema, { type: "enum" }) })).toBeNull();
  });
  it("keeps supported model overrides and drops incompatible compaction on a switch", () => {
    const model = create(ModelInfoSchema, { id: "new", supportedThinkingLevels: ["high"] });
    expect(
      selectedModelValue(
        { id: "old", temperature: 0.5, thinking_level: "high", compaction_threshold: 100 },
        { id: "new" },
        model,
      ),
    ).toEqual({ id: "new", temperature: 0.5, thinking_level: "high" });
    expect(
      selectedModelValue(
        { id: "new", thinking_level: "low", compaction_threshold: 100 },
        { id: "new" },
        model,
      ),
    ).toEqual({ id: "new", compaction_threshold: 100 });
  });
  it("uses the first model input and nests grouped overrides without dropping siblings", () => {
    const model = create(InputSchema, { type: "model" });
    const group = create(InputSchema, {
      type: "group",
      config: { case: "groupInput", value: { inputs: { model } } },
    });
    expect(modelInputPath({ agent: group, model })).toEqual(["agent", "model"]);
    expect(modelOverride(["agent", "model"], { id: "m" }, { agent: { mode: "plan" } })).toEqual({
      agent: { mode: "plan", model: { id: "m" } },
    });
    expect(modelOverride(["model"], { id: "m" })).toEqual({ model: { id: "m" } });
  });
});
