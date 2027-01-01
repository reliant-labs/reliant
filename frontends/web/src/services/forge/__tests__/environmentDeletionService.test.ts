// Copyright (c) 2027 Reliant Labs

/**
 * The two calls environmentDeletionService.ts describes by hand, on the wire:
 * the paths and the JSON forge's `env delete` sends and reads too, an `org_id`
 * the org interceptor can fill in, and the generated service as soon as it has
 * both.
 */

import { describe, expect, it } from "vitest";
import { create, fromJson, toJson, type DescService } from "@bufbuild/protobuf";

import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import {
  BeginEnvironmentDeletionStepUpRequestSchema,
  BeginEnvironmentDeletionStepUpResponseSchema,
  CompleteEnvironmentDeletionStepUpRequestSchema,
  CompleteEnvironmentDeletionStepUpResponseSchema,
  EnvironmentDeletionService,
  withDeletionStepUp,
} from "../environmentDeletionService";

describe("the calls behind the code for deleting an environment", () => {
  it("are DeployService's, and name the request's org", () => {
    const { beginEnvironmentDeletionStepUp: begin, completeEnvironmentDeletionStepUp: complete } = EnvironmentDeletionService.method;
    expect(EnvironmentDeletionService.typeName).toBe(DeployService.typeName);
    expect([begin.name, complete.name]).toEqual(["BeginEnvironmentDeletionStepUp", "CompleteEnvironmentDeletionStepUp"]);
    for (const { input } of [begin, complete]) expect(input.fields.some((f) => f.name === "org_id")).toBe(true);
  });

  it("send and read the contract's JSON", () => {
    const begin = create(BeginEnvironmentDeletionStepUpRequestSchema, { environmentId: "env_1", orgId: "org_1" });
    expect(toJson(BeginEnvironmentDeletionStepUpRequestSchema, begin)).toEqual({ environmentId: "env_1", orgId: "org_1" });
    const complete = create(CompleteEnvironmentDeletionStepUpRequestSchema, { environmentId: "env_1", code: "abcde-fghjk" });
    expect(toJson(CompleteEnvironmentDeletionStepUpRequestSchema, complete)).toEqual({ environmentId: "env_1", code: "abcde-fghjk" });

    const sent = fromJson(BeginEnvironmentDeletionStepUpResponseSchema, { sentTo: "a***@acme.dev", expiresAt: "2027-01-01T08:10:00Z" });
    expect(sent.sentTo).toBe("a***@acme.dev");
    expect(Number(sent.expiresAt?.seconds)).toBe(Date.parse("2027-01-01T08:10:00Z") / 1000);
    const grant = fromJson(CompleteEnvironmentDeletionStepUpResponseSchema, { validUntil: "2027-01-01T08:15:00Z" });
    expect(Number(grant.validUntil?.seconds)).toBe(Date.parse("2027-01-01T08:15:00Z") / 1000);
  });

  it("are the generated service's own once it has both", () => {
    const having = (...names: string[]) => ({ ...DeployService, methods: names.map((name) => ({ name })) }) as unknown as DescService;
    const both = having("DeleteEnvironment", "BeginEnvironmentDeletionStepUp", "CompleteEnvironmentDeletionStepUp");
    expect(withDeletionStepUp(both)).toBe(both);
    const one = having("DeleteEnvironment", "BeginEnvironmentDeletionStepUp");
    expect(withDeletionStepUp(one)).not.toBe(one);
  });
});
