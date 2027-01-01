// Copyright (c) 2025 Reliant Labs
import { create, fromJson } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "@jest/globals";
import { InputSchema } from "../src/gen/reliant/v1/workflow_v2_pb";
import {
  nativeWorkflowSettings,
  nativeWorkflowSettingValue,
  parseWorkflowSettingText,
} from "../src/lib/workflow-settings";

describe("native scalar workflow settings adapter", () => {
  const toggle = create(InputSchema, {
    type: "boolean",
    config: { case: "booleanInput", value: { default: false } },
  });
  const count = create(InputSchema, {
    type: "number",
    config: { case: "numberInput", value: { default: 0 } },
  });
  const choice = create(InputSchema, {
    type: "enum",
    config: {
      case: "enumInput",
      value: {
        enumValues: ["", "quiet", "quiet"],
        default: fromJson(ValueSchema, ""),
      },
    },
  });

  it("uses generated oneofs and skips hidden or unsupported fields", () => {
    const groups = nativeWorkflowSettings(
      {
        toggle,
        "flat.count": count,
        modeOverride: choice,
        missing: create(InputSchema, { type: "boolean" }),
        integer: create(InputSchema, {
          type: "integer",
          config: { case: "integerInput", value: {} },
        }),
        malformed: create(InputSchema, {
          type: "string",
          config: { case: "numberInput", value: {} },
        }),
        hidden: create(InputSchema, {
          type: "number",
          config: { case: "numberInput", value: { base: { ui: "hidden" } } },
        }),
        secretGroup: create(InputSchema, {
          type: "group",
          config: { case: "groupInput", value: { base: { ui: "hidden" }, inputs: { toggle } } },
        }),
        advanced: create(InputSchema, {
          type: "group",
          config: { case: "groupInput", value: { inputs: { choice, thinking_level: choice } } },
        }),
        multi: create(InputSchema, {
          type: "enum",
          config: { case: "enumInput", value: { multi: true, enumValues: ["a"] } },
        }),
        badDefault: create(InputSchema, {
          type: "enum",
          config: {
            case: "enumInput",
            value: {
              default: fromJson(ValueSchema, false),
              enumValues: ["a"],
            },
          },
        }),
        patterned: create(InputSchema, {
          type: "string",
          config: { case: "stringInput", value: { pattern: "[broken" } },
        }),
      },
      ["modeOverride"],
    );
    expect(groups.map((group) => group.params.map(([name]) => name))).toEqual([
      ["toggle"],
      ["advanced.choice"],
      ["flat.count"],
    ]);
    expect(groups[1].params[0][1]).toMatchObject({
      type: "enum",
      options: ["", "quiet"],
      defaultValue: "",
    });
  });

  it("resolves null or unset for display without coercing stored scalars or traversing dotted keys", () => {
    const groups = nativeWorkflowSettings({ toggle, "flat.count": count, choice }, []);
    const fields = Object.fromEntries(groups.flatMap((group) => group.params));
    const values = Object.freeze({
      toggle: false,
      "flat.count": null,
      flat: { count: 9 },
      choice: "",
    });
    expect(nativeWorkflowSettingValue({}, "toggle", fields.toggle)).toBe(false);
    expect(
      nativeWorkflowSettingValue(values, "toggle", { type: "boolean", defaultValue: true }),
    ).toBe(false);
    expect(nativeWorkflowSettingValue(values, "flat.count", fields["flat.count"])).toBe(0);
    expect(
      nativeWorkflowSettingValue({ "flat.count": 0 }, "flat.count", {
        type: "number",
        defaultValue: 1,
      }),
    ).toBe(0);
    expect(nativeWorkflowSettingValue(values, "choice", fields.choice)).toBe("");
    expect(
      nativeWorkflowSettingValue({ toggle: "false" }, "toggle", fields.toggle),
    ).toBeUndefined();
    expect(nativeWorkflowSettingValue({}, "toggle", { type: "boolean" })).toBeUndefined();
    expect(values["flat.count"]).toBeNull();
  });

  it("rejects invalid decimal drafts or bounds rather than coercing them", () => {
    const decimal = { type: "number", min: -2, max: 3 } as const;
    for (const text of ["", "-", "1e", "1e999", "0x2", "1abc", "NaN", "Infinity", "4", "-3"]) {
      expect(parseWorkflowSettingText(decimal, text)).toHaveProperty("error");
    }
    expect(parseWorkflowSettingText(decimal, "0")).toEqual({ value: 0 });
    expect(parseWorkflowSettingText(decimal, "-.5")).toEqual({ value: -0.5 });
    expect(parseWorkflowSettingText({ type: "string" }, "")).toEqual({ value: "" });
    expect(parseWorkflowSettingText({ type: "string", maxLength: 3 }, "🙂")).toHaveProperty(
      "error",
    );
    expect(parseWorkflowSettingText({ type: "string", minLength: 4 }, "🙂")).toEqual({
      value: "🙂",
    });
  });
});
