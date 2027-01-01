// Copyright (c) 2027 Reliant Labs

/**
 * The two DeployService calls behind the code that confirms deleting a
 * protected environment, described by hand until they are vendored:
 * BeginEnvironmentDeletionStepUp emails the code, and
 * CompleteEnvironmentDeletionStepUp confirms it (forge's `env delete` makes
 * the same two calls).
 *
 * WHY BY HAND. The vendored deploy.proto doesn't have them, so the generated
 * DeployService has no such methods. Described here, they still go through the
 * app's real Connect transport: its interceptors, the request's org (filled in
 * because both requests have an `org_id`) and a TransportScope.
 * services/controlPlane/tests/costService.ts does the same for GetTestCost.
 *
 * ONLY THESE TWO METHODS, unlike costService.ts: no fixture pack answers them,
 * so nothing needs DeployService's other methods from the same descriptor.
 *
 * SELF-RETIRING. Once the generated DeployService carries both, this module
 * hands that back unchanged; delete the module then and call the generated
 * mutations.
 */

import { create, createFileRegistry, type DescMessage, type DescService, type Message } from "@bufbuild/protobuf";
import type { GenMessage, GenService } from "@bufbuild/protobuf/codegenv2";
import {
  FieldDescriptorProto_Label,
  FieldDescriptorProto_Type,
  FileDescriptorProtoSchema,
  file_google_protobuf_timestamp,
  type Timestamp,
} from "@bufbuild/protobuf/wkt";

import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";

const PACKAGE = "controlplane.v1";
const BEGIN = "BeginEnvironmentDeletionStepUp";
const COMPLETE = "CompleteEnvironmentDeletionStepUp";

const label = FieldDescriptorProto_Label.OPTIONAL;
const text = (name: string, jsonName: string, number: number) => ({ name, jsonName, number, label, type: FieldDescriptorProto_Type.STRING });
const timestamp = (name: string, jsonName: string, number: number) => ({
  name,
  jsonName,
  number,
  label,
  type: FieldDescriptorProto_Type.MESSAGE,
  typeName: ".google.protobuf.Timestamp",
});
/** proto3 `optional string org_id`: presence is tracked, by a synthetic oneof. */
const orgId = (number: number) => ({ ...text("org_id", "orgId", number), proto3Optional: true, oneofIndex: 0 });
const oneofDecl = [{ name: "_org_id" }];

const method = (name: string) => ({ name, inputType: `.${PACKAGE}.${name}Request`, outputType: `.${PACKAGE}.${name}Response` });

function describe(): DescService {
  const file = create(FileDescriptorProtoSchema, {
    name: "services/deploy/v1/environment_deletion_step_up.proto",
    package: PACKAGE,
    syntax: "proto3",
    dependency: [file_google_protobuf_timestamp.proto.name],
    messageType: [
      { name: `${BEGIN}Request`, field: [text("environment_id", "environmentId", 1), orgId(2)], oneofDecl },
      { name: `${BEGIN}Response`, field: [text("sent_to", "sentTo", 1), timestamp("expires_at", "expiresAt", 2)] },
      { name: `${COMPLETE}Request`, field: [text("environment_id", "environmentId", 1), text("code", "code", 2), orgId(3)], oneofDecl },
      { name: `${COMPLETE}Response`, field: [timestamp("valid_until", "validUntil", 1)] },
    ],
    service: [{ name: "DeployService", method: [method(BEGIN), method(COMPLETE)] }],
  });
  const registry = createFileRegistry(file, (name) => (name === file_google_protobuf_timestamp.proto.name ? file_google_protobuf_timestamp : undefined));
  const built = registry.getService(`${PACKAGE}.DeployService`);
  if (!built) throw new Error("environmentDeletionService: DeployService did not build");
  return built;
}

/** `generated` once it carries both calls; until then, the description above. */
export function withDeletionStepUp(generated: DescService): DescService {
  const has = (name: string) => generated.methods.some((m) => m.name === name);
  return has(BEGIN) && has(COMPLETE) ? generated : describe();
}

const service = withDeletionStepUp(DeployService);

function messageOf(name: string, side: "input" | "output"): DescMessage {
  return service.methods.find((m) => m.name === name)![side];
}

export const BeginEnvironmentDeletionStepUpRequestSchema = messageOf(BEGIN, "input") as GenMessage<
  Message<"controlplane.v1.BeginEnvironmentDeletionStepUpRequest"> & { environmentId: string; orgId?: string }
>;
export const BeginEnvironmentDeletionStepUpResponseSchema = messageOf(BEGIN, "output") as GenMessage<
  Message<"controlplane.v1.BeginEnvironmentDeletionStepUpResponse"> & { sentTo: string; expiresAt?: Timestamp }
>;
export const CompleteEnvironmentDeletionStepUpRequestSchema = messageOf(COMPLETE, "input") as GenMessage<
  Message<"controlplane.v1.CompleteEnvironmentDeletionStepUpRequest"> & { environmentId: string; code: string; orgId?: string }
>;
export const CompleteEnvironmentDeletionStepUpResponseSchema = messageOf(COMPLETE, "output") as GenMessage<
  Message<"controlplane.v1.CompleteEnvironmentDeletionStepUpResponse"> & { validUntil?: Timestamp }
>;

/** DeployService, typed as a generated service would type these two methods. */
export const EnvironmentDeletionService = service as GenService<{
  beginEnvironmentDeletionStepUp: {
    methodKind: "unary";
    input: typeof BeginEnvironmentDeletionStepUpRequestSchema;
    output: typeof BeginEnvironmentDeletionStepUpResponseSchema;
  };
  completeEnvironmentDeletionStepUp: {
    methodKind: "unary";
    input: typeof CompleteEnvironmentDeletionStepUpRequestSchema;
    output: typeof CompleteEnvironmentDeletionStepUpResponseSchema;
  };
}>;
