// Copyright (c) 2026 Reliant Labs

/**
 * `controlplane.v1.TestsService/GetTestCost`, described by hand until it is
 * vendored: where CI time goes, per lane and per test (control-plane
 * proto/services/tests/v1/tests.proto, the "where CI time goes" design's
 * settled contract).
 *
 * WHY BY HAND. reliant vendors control-plane's protos only from a commit on
 * control-plane main (`task contract:controlplane:check`), and GetTestCost is
 * not on main yet, so the generated TestsService has no such method. This
 * module builds TestsService again from the vendored tests.proto with the
 * contract's messages and GetTestCost added (their field numbers and names),
 * so the call goes through the app's real Connect transport (its
 * interceptors, the org, a TransportScope's fixture) and its answer is parsed
 * as protojson parses it: int64 as bigint, timestamps and durations as
 * messages. wire.ts maps it like every other TestsService read.
 *
 * A SUPERSET, NOT A SIBLING. The service built here has every vendored
 * method too, under the same name: whatever routes calls by service (the
 * fixture transport mounts one router per service name, fixtures/transport.ts)
 * then serves all of TestsService from one descriptor, never one that lacks
 * the others' methods. TestKey and TestFlakeState are tests.proto's own.
 *
 * SELF-RETIRING. Once GetTestCost is on control-plane main and re-vendored,
 * the generated TestsService carries it and this module hands that back
 * unchanged; delete the module then and call the generated client.
 */

import { clone, create, createFileRegistry, type DescFile, type DescMessage, type DescService, type Message, type MessageInitShape } from "@bufbuild/protobuf";
import type { GenMessage, GenService } from "@bufbuild/protobuf/codegenv2";
import {
  FieldDescriptorProto_Label,
  FieldDescriptorProto_Type,
  FileDescriptorProtoSchema,
  file_google_protobuf_duration,
  MethodDescriptorProtoSchema,
  MethodOptions_IdempotencyLevel,
  DescriptorProtoSchema,
  type FieldDescriptorProto,
} from "@bufbuild/protobuf/wkt";

import { file_services_tests_v1_tests, TestsService } from "@/gen/controlplane/services/tests/v1/tests_pb";

import type { WireCostRequest, WireCostResponse } from "./wire";

const PACKAGE = "controlplane.v1";
const T = FieldDescriptorProto_Type;

type Kind = "string" | "int64" | "int32" | "double" | "bool" | { message: string } | { enum: string };

interface FieldSpec {
  name: string;
  number: number;
  kind: Kind;
  repeated?: boolean;
  /** proto3 `optional`: presence is tracked (a synthetic oneof). */
  optional?: boolean;
}

/** snake_case to the JSON name protoc writes (lowerCamelCase). */
const jsonName = (name: string) => name.replace(/_([a-z0-9])/g, (_, c: string) => c.toUpperCase());

function typeOf(kind: Kind): Pick<FieldDescriptorProto, "type" | "typeName"> {
  if (typeof kind === "object") {
    return "message" in kind ? { type: T.MESSAGE, typeName: kind.message } : { type: T.ENUM, typeName: kind.enum };
  }
  return { type: { string: T.STRING, int64: T.INT64, int32: T.INT32, double: T.DOUBLE, bool: T.BOOL }[kind], typeName: "" };
}

function message(name: string, fields: FieldSpec[]): MessageInitShape<typeof DescriptorProtoSchema> {
  const optional = fields.filter((f) => f.optional);
  return {
    name,
    field: fields.map((f) => ({
      name: f.name,
      number: f.number,
      jsonName: jsonName(f.name),
      label: f.repeated ? FieldDescriptorProto_Label.REPEATED : FieldDescriptorProto_Label.OPTIONAL,
      ...typeOf(f.kind),
      ...(f.optional ? { proto3Optional: true, oneofIndex: optional.indexOf(f) } : {}),
    })),
    oneofDecl: optional.map((f) => ({ name: `_${f.name}` })),
  };
}

const TIMESTAMP = { message: ".google.protobuf.Timestamp" };
const STAT = { message: `.${PACKAGE}.TestCostStat` };

/** The contract's messages (the design's "SETTLED INTERFACE CONTRACTS", with the 06:55Z pr_failures additions). */
const COST_MESSAGES = [
  message("GetTestCostRequest", [
    { name: "project", number: 1, kind: "string" },
    { name: "projects", number: 2, kind: "string", repeated: true },
    { name: "window", number: 3, kind: { message: ".google.protobuf.Duration" } },
    { name: "lane", number: 4, kind: "string", optional: true },
    { name: "event", number: 5, kind: "string", optional: true },
    { name: "top", number: 6, kind: "int32" },
    { name: "org_id", number: 7, kind: "string", optional: true },
  ]),
  message("TestCostStat", [
    { name: "total_ms", number: 1, kind: "int64" },
    { name: "median_ms", number: 2, kind: "int64" },
    { name: "p90_ms", number: 3, kind: "int64" },
  ]),
  message("TestLaneCost", [
    { name: "project", number: 1, kind: "string" },
    { name: "lane", number: 2, kind: "string" },
    { name: "event", number: 3, kind: "string" },
    { name: "runs", number: 4, kind: "int64" },
    { name: "runs_per_day", number: 5, kind: "double" },
    { name: "wall", number: 6, kind: STAT },
    { name: "cpu", number: 7, kind: STAT },
    { name: "cpu_runs", number: 8, kind: "int64" },
    { name: "failed_runs", number: 9, kind: "int64" },
    { name: "real_failed_runs", number: 10, kind: "int64" },
    { name: "flaky_runs", number: 11, kind: "int64" },
    { name: "last_real_failure_at", number: 12, kind: TIMESTAMP },
    { name: "hosts", number: 13, kind: "string", repeated: true },
    { name: "cost_share", number: 14, kind: "double" },
    { name: "cost_basis", number: 15, kind: "string" },
    { name: "candidate", number: 16, kind: "bool" },
    { name: "no_tests", number: 17, kind: "bool" },
    { name: "pr_failed_runs", number: 18, kind: "int64" },
  ]),
  message("TestCaseCost", [
    { name: "test", number: 1, kind: { message: `.${PACKAGE}.TestKey` } },
    { name: "project", number: 2, kind: "string" },
    { name: "lanes", number: 3, kind: "string", repeated: true },
    { name: "runs", number: 4, kind: "int64" },
    { name: "runs_per_day", number: 5, kind: "double" },
    { name: "duration", number: 6, kind: STAT },
    { name: "failures", number: 7, kind: "int64" },
    { name: "real_failures", number: 8, kind: "int64" },
    { name: "flake_state", number: 9, kind: { enum: `.${PACKAGE}.TestFlakeState` } },
    { name: "last_real_failure_at", number: 10, kind: TIMESTAMP },
    { name: "cost_share", number: 11, kind: "double" },
    { name: "candidate", number: 12, kind: "bool" },
    { name: "pr_failures", number: 13, kind: "int64" },
  ]),
  message("TestCostTotals", [
    { name: "runs", number: 1, kind: "int64" },
    { name: "wall_ms", number: 2, kind: "int64" },
    { name: "cpu_ms", number: 3, kind: "int64" },
    { name: "cpu_runs", number: 4, kind: "int64" },
    { name: "test_ms", number: 5, kind: "int64" },
  ]),
  message("GetTestCostResponse", [
    { name: "since", number: 1, kind: TIMESTAMP },
    { name: "lanes", number: 2, kind: { message: `.${PACKAGE}.TestLaneCost` }, repeated: true },
    { name: "tests", number: 3, kind: { message: `.${PACKAGE}.TestCaseCost` }, repeated: true },
    { name: "totals", number: 4, kind: { message: `.${PACKAGE}.TestCostTotals` } },
    { name: "min_test_ms", number: 5, kind: "int64" },
    { name: "notes", number: 6, kind: "string", repeated: true },
  ]),
];

const DURATION_PROTO = "google/protobuf/duration.proto";

/** tests.proto, with the cost messages and GetTestCost added: its own file, in a registry of its own. */
function withCost(vendored: DescFile): DescService {
  const file = clone(FileDescriptorProtoSchema, vendored.proto);
  file.name = "services/tests/v1/tests_with_cost.proto";
  if (!file.dependency.includes(DURATION_PROTO)) file.dependency.push(DURATION_PROTO);
  file.messageType.push(...COST_MESSAGES.map((m) => create(DescriptorProtoSchema, m)));
  const service = file.service.find((s) => s.name === "TestsService");
  if (!service) throw new Error("costService: the vendored tests.proto has no TestsService");
  service.method.push(
    create(MethodDescriptorProtoSchema, {
      name: "GetTestCost",
      inputType: `.${PACKAGE}.GetTestCostRequest`,
      outputType: `.${PACKAGE}.GetTestCostResponse`,
      options: { idempotencyLevel: MethodOptions_IdempotencyLevel.NO_SIDE_EFFECTS },
    })
  );
  const deps = [...vendored.dependencies, file_google_protobuf_duration];
  const registry = createFileRegistry(file, (name) => deps.find((dep) => dep.proto.name === name));
  const built = registry.getService(`${PACKAGE}.TestsService`);
  if (!built) throw new Error("costService: TestsService did not build");
  return built;
}

/** The vendored TestsService once it carries GetTestCost; until then, the superset built here. */
const service: DescService = TestsService.methods.some((m) => m.name === "GetTestCost") ? TestsService : withCost(file_services_tests_v1_tests);

function messageOf(name: "GetTestCostRequest" | "GetTestCostResponse"): DescMessage {
  const method = service.methods.find((m) => m.name === "GetTestCost")!;
  return name === "GetTestCostRequest" ? method.input : method.output;
}

/**
 * The request and response messages, typed by wire.ts's interfaces: the
 * structural subset of them the client sends and reads, as a generated file
 * would type the whole message.
 */
export const GetTestCostRequestSchema = messageOf("GetTestCostRequest") as GenMessage<Message<"controlplane.v1.GetTestCostRequest"> & WireCostRequest>;
export const GetTestCostResponseSchema = messageOf("GetTestCostResponse") as GenMessage<Message<"controlplane.v1.GetTestCostResponse"> & WireCostResponse>;

/**
 * TestsService with GetTestCost, typed as a generated service would type that
 * one method (its other methods are there too, for whatever routes by
 * service; call those through the generated TestsService).
 */
export const TestsCostService = service as GenService<{
  getTestCost: { methodKind: "unary"; input: typeof GetTestCostRequestSchema; output: typeof GetTestCostResponseSchema };
}>;

/** `TestsService/GetTestCost`, as mock transports and fixture packs key it. */
export const GET_TEST_COST = `${PACKAGE}.TestsService/GetTestCost`;
