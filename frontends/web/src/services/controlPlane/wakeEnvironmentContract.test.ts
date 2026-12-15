import { getOption } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { method } from "@/gen/forge/v1/forge_pb";

describe("WakeEnvironment authorization contract", () => {
  it("requires authentication in the generated descriptor", () => {
    expect(getOption(DeployService.method.wakeEnvironment, method).authRequired).toBe(true);
  });

  it("retains environment and optional org scoping in the generated request", () => {
    const input = DeployService.method.wakeEnvironment.input;
    expect(input.typeName).toBe("controlplane.v1.WakeEnvironmentRequest");
    expect(input.fields.find((field) => field.name === "environment_id")?.proto).toMatchObject({ number: 1, type: 9 });
    expect(input.fields.find((field) => field.name === "org_id")?.proto).toMatchObject({ number: 2, type: 9, proto3Optional: true });
  });
});
