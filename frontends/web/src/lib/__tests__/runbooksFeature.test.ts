import { describe, expect, it } from "vitest";

import { runbooksUIEnabled } from "../runbooksFeature";
import { setRuntimeConfig } from "@/test/runtimeConfig";

describe("runbooks runtime feature gate", () => {
  it("defaults off without a document or key", () => {
    setRuntimeConfig({});
    expect(runbooksUIEnabled()).toBe(false);
    setRuntimeConfig({});
    delete window.__FORGE_CONFIG__;
    expect(runbooksUIEnabled()).toBe(false);
  });

  it.each(["", "invalid", "TRUE", "1", "false", "true", false, true, 1, null, {}, []])("only accepts string true: %j", (value) => {
    setRuntimeConfig({ RUNBOOKS_UI: value as string });
    expect(runbooksUIEnabled()).toBe(value === "true");
  });
});
