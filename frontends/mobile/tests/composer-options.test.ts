import { create, fromJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { PresetInfoSchema } from "../src/gen/reliant/v1/preset_pb";
import { describe, expect, it } from "@jest/globals";
import { InputSchema } from "../src/gen/reliant/v1/workflow_v2_pb";
import {
  modeInput,
  modelInputPath,
  modelOverride,
  presetParams,
  selectedModelValue,
} from "../src/lib/composer-options";
import { ModelInfoSchema } from "../src/gen/reliant/v1/catalog_pb";

describe("composer model eligibility and payload", () => {
  it("derives execution mode options from the toolbar schema, not arbitrary enums", () => {
    const input = create(InputSchema, {
      type: "enum",
      config: {
        case: "enumInput",
        value: {
          base: { ui: "toolbar" },
          enumValues: ["manual", "auto", "plan"],
          default: fromJson(ValueSchema, "auto"),
        },
      },
    });
    expect(modeInput({ mode: input })).toEqual({
      name: "mode",
      choices: ["manual", "plan"],
      defaultValue: "auto",
    });
    expect(
      modeInput({
        other: create(InputSchema, {
          type: "enum",
          config: {
            case: "enumInput",
            value: { base: { ui: "toolbar" }, enumValues: ["fast", "slow"] },
          },
        }),
      }),
    ).toBeNull();
  });
  it("uses server preset values and normalizes a string model without losing other params", () => {
    const preset = create(PresetInfoSchema, {
      params: {
        model: fromJson(ValueSchema, "model-id"),
        mode: fromJson(ValueSchema, "plan"),
        tools: fromJson(ValueSchema, ["one"]),
      },
    });
    expect(presetParams(preset)).toEqual({
      model: { id: "model-id" },
      mode: "plan",
      tools: ["one"],
    });
  });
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
