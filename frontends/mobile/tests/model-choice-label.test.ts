import { describe, expect, it } from "@jest/globals";
import type { ModelInfo } from "../src/gen/reliant/v1/catalog_pb";
import { modelLabelForId } from "../src/lib/model-choice";

const models = [
  { id: "first", name: "First" },
  { id: "chosen", name: "Human name" },
] as ModelInfo[];

describe("modelLabelForId", () => {
  it("uses the exact model id, never catalog order", () => {
    expect(modelLabelForId("chosen", models)).toBe("Human name");
    expect(modelLabelForId("missing", models)).toBeUndefined();
  });
  it("does not mistake expressions, selectors or ambiguous names for a model", () => {
    expect(modelLabelForId("{{ inputs.model }}", models)).toBeUndefined();
    expect(modelLabelForId({ tags: ["flagship"] }, models)).toBeUndefined();
    expect(
      modelLabelForId("chosen", [...models, { id: "chosen", name: "Other" } as ModelInfo]),
    ).toBeUndefined();
  });
});
