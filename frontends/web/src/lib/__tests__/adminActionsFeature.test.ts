import { describe, expect, it } from "vitest";

import { adminActionsUIEnabled } from "../adminActionsFeature";
import { setRuntimeConfig } from "@/test/runtimeConfig";

describe("admin actions runtime feature gate", () => {
  it("defaults off without a document or key", () => {
    setRuntimeConfig({});
    expect(adminActionsUIEnabled()).toBe(false);
    setRuntimeConfig({});
    delete window.__FORGE_CONFIG__;
    expect(adminActionsUIEnabled()).toBe(false);
  });

  it.each(["", "invalid", "TRUE", "1", "false", "true", false, true, 1, null, {}, []])("only accepts string true: %j", (value) => {
    setRuntimeConfig({ ADMIN_ACTIONS_UI: value as string });
    expect(adminActionsUIEnabled()).toBe(value === "true");
  });
});
