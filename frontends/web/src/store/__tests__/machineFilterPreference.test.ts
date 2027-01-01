import { describe, expect, it } from "vitest";
import {
  decodeMachineFilter,
  parseMachineFilter,
  serializeMachineFilter,
  machineFilterPreferenceScope,
} from "@reliantlabs/app-core/machine-filter-preference";

describe("machine filter preference codec", () => {
  it("keeps the existing web array/null representation", () => {
    expect(decodeMachineFilter(["one", "__no_machine__"])).toEqual([
      "one",
      "__no_machine__",
    ]);
    expect(parseMachineFilter(serializeMachineFilter(["one"]))).toEqual([
      "one",
    ]);
    expect(serializeMachineFilter(null)).toBe("null");
    expect(decodeMachineFilter([])).toEqual([]);
  });
  it("defaults malformed values and separates scopes", () => {
    expect(parseMachineFilter("broken")).toBeNull();
    expect(decodeMachineFilter(["one", 3])).toBeNull();
    expect(machineFilterPreferenceScope("a", "b:c", "d")).not.toBe(
      machineFilterPreferenceScope("a", "b", "c:d"),
    );
  });
});
