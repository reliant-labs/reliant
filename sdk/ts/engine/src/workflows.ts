// engine.workflows: your published workflow catalog. Each publish is an
// immutable version (triage@v1, v2, ...); each run is pinned to the version it
// started with.

import { createClient, type Client, type Transport } from "@connectrpc/connect";
import {
  EngineWorkflowService,
  type PublishedWorkflow as PublishedWorkflowPb,
  type WorkflowBundle as WorkflowBundlePb,
  type WorkflowVersion as WorkflowVersionPb,
} from "./gen/reliant/engine/v1/workflow_pb.js";
import { call, type CallContext, type CallOptions } from "./call.js";
import { toDate } from "./convert.js";
import { missingField } from "./errors.js";

/**
 * What a version holds, as files: path → YAML. A workflow's path is as it
 * would sit in a project's .reliant/workflows ("triage.yaml"), a preset's as
 * in .reliant/presets.
 */
export interface WorkflowFiles {
  workflows: Record<string, string>;
  presets?: Record<string, string>;
}

/** One immutable version of a published workflow. */
export interface WorkflowVersion {
  /** The workflow's name in the catalog: the slug of its root's `name:`. */
  name: string;
  /** 1, 2, 3, ... per name. */
  version: number;
  /** Identifies the version across names. */
  versionId: string;
  /** sha256 (hex) of the bundle's files. */
  bundleHash: string;
  description: string;
  /** The labels pointing at it ("prod"). */
  labels: string[];
  deprecated: boolean;
  deprecationReason: string;
  deprecatedAt: Date | undefined;
  /** Why a run of it needs a machine; empty when it runs with none. */
  requiresMachine: string[];
  sizeBytes: number;
  createdAt: Date | undefined;
}

/** One workflow of the catalog. */
export interface PublishedWorkflow {
  name: string;
  /** The newest version number, deprecated or not. */
  latestVersion: number;
  /** The version a bare name runs: the newest not deprecated. */
  current: WorkflowVersion | undefined;
  /** Each label and the version it points at. */
  labels: Record<string, number>;
  createdAt: Date | undefined;
  updatedAt: Date | undefined;
}

export interface PublishWorkflowParams {
  /**
   * The root workflow's YAML, for a bundle of one workflow. Give this or
   * `files`.
   */
  workflow?: string;
  /** Every file of the bundle. Give this or `workflow`. */
  files?: WorkflowFiles;
  /** The root workflow's `name:`; may be left out when the bundle holds one workflow. */
  name?: string;
  /**
   * Makes the publish safe to retry for 24 hours. The SDK retries a publish
   * automatically only when it carries one.
   */
  idempotencyKey?: string;
  /** The version this publish must be: the next one, or an existing one with exactly this bundle. */
  version?: number;
  /** Labels to point at the published version ("prod"). */
  promote?: string[];
  description?: string;
}

export interface PublishWorkflowResult {
  version: WorkflowVersion;
  /** False when an existing version was returned (a retry, or an unchanged bundle). */
  created: boolean;
}

export interface ValidateWorkflowResult {
  /** True when publish would accept the bundle. */
  valid: boolean;
  /** Why it would be refused. */
  problems: string[];
  /** The name it would publish as. */
  name: string;
  bundleHash: string;
  requiresMachine: string[];
  sizeBytes: number;
}

export interface WorkflowWithFiles {
  version: WorkflowVersion;
  files: WorkflowFiles;
  latestVersion: number;
}

export function workflowVersionFromProto(v: WorkflowVersionPb | undefined): WorkflowVersion {
  if (!v) throw missingField("version");
  return {
    name: v.name,
    version: v.version,
    versionId: v.versionId,
    bundleHash: v.bundleHash,
    description: v.description,
    labels: [...v.labels],
    deprecated: v.deprecated,
    deprecationReason: v.deprecationReason,
    deprecatedAt: toDate(v.deprecateTime),
    requiresMachine: [...v.requiresMachine],
    sizeBytes: v.sizeBytes,
    createdAt: toDate(v.createTime),
  };
}

function publishedFromProto(w: PublishedWorkflowPb): PublishedWorkflow {
  return {
    name: w.name,
    latestVersion: w.latestVersion,
    current: w.current ? workflowVersionFromProto(w.current) : undefined,
    labels: { ...w.labels },
    createdAt: toDate(w.createTime),
    updatedAt: toDate(w.updateTime),
  };
}

function bundle(params: { workflow?: string; files?: WorkflowFiles; name?: string }) {
  if ((params.workflow === undefined) === (params.files === undefined)) {
    throw new TypeError("give exactly one of `workflow` (one YAML document) and `files`");
  }
  const files = params.files ?? { workflows: { [`${params.name || "workflow"}.yaml`]: params.workflow ?? "" } };
  const list = (m: Record<string, string> | undefined) =>
    Object.entries(m ?? {}).map(([path, content]) => ({ path, content }));
  return { workflows: list(files.workflows), presets: list(files.presets) };
}

function filesFromProto(b: WorkflowBundlePb | undefined): WorkflowFiles {
  const map = (fs: { path: string; content: string }[] | undefined) =>
    Object.fromEntries((fs ?? []).map((f) => [f.path, f.content]));
  return { workflows: map(b?.workflows), presets: map(b?.presets) };
}

export class WorkflowsClient {
  private readonly client: Client<typeof EngineWorkflowService>;

  constructor(
    transport: Transport,
    private readonly ctx: CallContext,
  ) {
    this.client = createClient(EngineWorkflowService, transport);
  }

  /**
   * Publish a bundle as the next version of its root workflow. A bundle the
   * publish gate refuses fails with reason `workflow_invalid`; check one first
   * with {@link validate}.
   */
  async publish(params: PublishWorkflowParams, options?: CallOptions): Promise<PublishWorkflowResult> {
    const req = {
      name: params.name ?? "",
      bundle: bundle(params),
      idempotencyKey: params.idempotencyKey,
      version: params.version,
      promote: params.promote ?? [],
      description: params.description ?? "",
    };
    const res = await call(
      this.ctx,
      EngineWorkflowService.method.publishWorkflow,
      () => this.client.publishWorkflow(req, options),
      options,
      params.idempotencyKey,
    );
    return { version: workflowVersionFromProto(res.version), created: res.created };
  }

  /** Run the publish gate over a bundle without publishing it. */
  async validate(
    params: { workflow?: string; files?: WorkflowFiles; name?: string },
    options?: CallOptions,
  ): Promise<ValidateWorkflowResult> {
    const res = await call(
      this.ctx,
      EngineWorkflowService.method.validateWorkflow,
      () => this.client.validateWorkflow({ name: params.name ?? "", bundle: bundle(params) }, options),
      options,
    );
    return {
      valid: res.valid,
      problems: [...res.problems],
      name: res.name,
      bundleHash: res.bundleHash,
      requiresMachine: [...res.requiresMachine],
      sizeBytes: res.sizeBytes,
    };
  }

  /**
   * One version with its files: `version` or `label` names it, neither is the
   * one a bare name runs.
   */
  async get(
    name: string,
    selector: { version?: number; label?: string } = {},
    options?: CallOptions,
  ): Promise<WorkflowWithFiles> {
    const sel =
      selector.version !== undefined
        ? ({ case: "version", value: selector.version } as const)
        : selector.label !== undefined
          ? ({ case: "label", value: selector.label } as const)
          : ({ case: undefined } as const);
    const res = await call(
      this.ctx,
      EngineWorkflowService.method.getWorkflow,
      () => this.client.getWorkflow({ name, selector: sel }, options),
      options,
    );
    return {
      version: workflowVersionFromProto(res.version),
      files: filesFromProto(res.bundle),
      latestVersion: res.latestVersion,
    };
  }

  /** One page of the catalog, by name. */
  async list(
    params: { pageSize?: number; pageToken?: string } = {},
    options?: CallOptions,
  ): Promise<{ workflows: PublishedWorkflow[]; nextPageToken: string }> {
    const res = await call(
      this.ctx,
      EngineWorkflowService.method.listWorkflows,
      () => this.client.listWorkflows({ pageSize: params.pageSize ?? 0, pageToken: params.pageToken ?? "" }, options),
      options,
    );
    return { workflows: res.workflows.map(publishedFromProto), nextPageToken: res.nextPageToken };
  }

  /**
   * Deprecate a version: a bare name no longer runs it. Named or labelled runs
   * still do, and pinned runs keep running.
   */
  async deprecate(name: string, version: number, reason = "", options?: CallOptions): Promise<WorkflowVersion> {
    const res = await call(
      this.ctx,
      EngineWorkflowService.method.deprecateWorkflowVersion,
      () => this.client.deprecateWorkflowVersion({ name, version, reason }, options),
      options,
    );
    return workflowVersionFromProto(res.version);
  }

  /** Point `label` at a version ("triage@prod" then runs it). */
  async promote(
    name: string,
    version: number,
    label: string,
    options?: CallOptions,
  ): Promise<{ version: WorkflowVersion; previousVersion: number }> {
    const res = await call(
      this.ctx,
      EngineWorkflowService.method.promoteWorkflowVersion,
      () => this.client.promoteWorkflowVersion({ name, version, label }, options),
      options,
    );
    return { version: workflowVersionFromProto(res.version), previousVersion: res.previousVersion };
  }
}
