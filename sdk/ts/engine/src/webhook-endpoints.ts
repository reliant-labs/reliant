// engine.webhookEndpoints: the URLs your run events are POSTed to, signed per
// Standard Webhooks (verify them with verifyWebhook), and their delivery log.

import { createClient, type Client, type Transport } from "@connectrpc/connect";
import {
  EngineWebhookEndpointService,
  WebhookDeliveryStatus as WebhookDeliveryStatusPb,
  WebhookEndpointDisabledReason,
  type WebhookDelivery as WebhookDeliveryPb,
  type WebhookEndpoint as WebhookEndpointPb,
} from "./gen/reliant/engine/v1/webhook_pb.js";
import { call, type CallContext, type CallOptions } from "./call.js";
import { int64ToNumber, msToDuration, toDate } from "./convert.js";
import { missingField } from "./errors.js";
import type { RunEventType } from "./events.js";

export interface WebhookEndpoint {
  id: string;
  /** The absolute https URL deliveries are POSTed to. */
  url: string;
  description: string;
  /** The event types delivered; empty delivers every type. */
  eventTypes: string[];
  enabled: boolean;
  /** Why it is disabled: by you, or after 3 days of failed attempts. */
  disabledReason: "user" | "failing" | undefined;
  disabledAt: Date | undefined;
  /** The first failed attempt since the last success; undefined while healthy. */
  failingSince: Date | undefined;
  createdAt: Date | undefined;
  updatedAt: Date | undefined;
}

export type WebhookDeliveryStatus = "pending" | "succeeded" | "failed";

export interface WebhookDelivery {
  /** whd-<endpoint>-<run>-<seq>. */
  id: string;
  endpointId: string;
  runId: string;
  seq: number;
  eventType: string;
  status: WebhookDeliveryStatus | "unspecified";
  /** The webhook-id header every attempt of it carries: dedupe on it. */
  messageId: string;
  attemptCount: number;
  createdAt: Date | undefined;
  completedAt: Date | undefined;
  /** The latest attempts, newest first. */
  attempts: {
    attempt: number;
    attemptedAt: Date | undefined;
    statusCode: number | undefined;
    latencyMs: number;
    error: string;
    succeeded: boolean;
  }[];
}

export interface CreateWebhookEndpointParams {
  url: string;
  description?: string;
  /** Deliver only these types; left out delivers every type. */
  eventTypes?: (RunEventType | (string & {}))[];
  /** Create it disabled. */
  disabled?: boolean;
}

export interface UpdateWebhookEndpointParams {
  url?: string;
  description?: string;
  /** The new filter; `[]` delivers every type. Left out keeps the filter. */
  eventTypes?: string[];
  enabled?: boolean;
}

function endpointFromProto(e: WebhookEndpointPb | undefined): WebhookEndpoint {
  if (!e) throw missingField("endpoint");
  return {
    id: e.id,
    url: e.url,
    description: e.description,
    eventTypes: [...e.eventTypes],
    enabled: e.enabled,
    disabledReason:
      e.disabledReason === WebhookEndpointDisabledReason.USER
        ? "user"
        : e.disabledReason === WebhookEndpointDisabledReason.FAILING
          ? "failing"
          : undefined,
    disabledAt: toDate(e.disableTime),
    failingSince: toDate(e.failingSince),
    createdAt: toDate(e.createTime),
    updatedAt: toDate(e.updateTime),
  };
}

const DELIVERY_STATUS: Record<WebhookDeliveryStatusPb, WebhookDelivery["status"]> = {
  [WebhookDeliveryStatusPb.UNSPECIFIED]: "unspecified",
  [WebhookDeliveryStatusPb.PENDING]: "pending",
  [WebhookDeliveryStatusPb.SUCCEEDED]: "succeeded",
  [WebhookDeliveryStatusPb.FAILED]: "failed",
};

function deliveryFromProto(d: WebhookDeliveryPb | undefined): WebhookDelivery {
  if (!d) throw missingField("delivery");
  return {
    id: d.id,
    endpointId: d.endpointId,
    runId: d.runId,
    seq: int64ToNumber(d.seq),
    eventType: d.eventType,
    status: DELIVERY_STATUS[d.status] ?? "unspecified",
    messageId: d.messageId,
    attemptCount: d.attemptCount,
    createdAt: toDate(d.createTime),
    completedAt: toDate(d.completeTime),
    attempts: d.attempts.map((a) => ({
      attempt: a.attempt,
      attemptedAt: toDate(a.attemptTime),
      statusCode: a.statusCode,
      latencyMs: a.latencyMs,
      error: a.error,
      succeeded: a.succeeded,
    })),
  };
}

export class WebhookEndpointsClient {
  private readonly client: Client<typeof EngineWebhookEndpointService>;

  constructor(
    transport: Transport,
    private readonly ctx: CallContext,
  ) {
    this.client = createClient(EngineWebhookEndpointService, transport);
  }

  /**
   * Register an endpoint. The result carries its signing secret
   * ("whsec_..."), returned only here: store it where your webhook handler
   * reads it.
   */
  async create(
    params: CreateWebhookEndpointParams,
    options?: CallOptions,
  ): Promise<{ endpoint: WebhookEndpoint; secret: string }> {
    const res = await call(
      this.ctx,
      EngineWebhookEndpointService.method.createWebhookEndpoint,
      () =>
        this.client.createWebhookEndpoint(
          {
            url: params.url,
            description: params.description ?? "",
            eventTypes: params.eventTypes ?? [],
            disabled: params.disabled ?? false,
          },
          options,
        ),
      options,
    );
    return { endpoint: endpointFromProto(res.endpoint), secret: res.secret };
  }

  /** Your endpoints, oldest first. */
  async list(options?: CallOptions): Promise<WebhookEndpoint[]> {
    const res = await call(
      this.ctx,
      EngineWebhookEndpointService.method.listWebhookEndpoints,
      () => this.client.listWebhookEndpoints({}, options),
      options,
    );
    return res.endpoints.map(endpointFromProto);
  }

  async get(endpointId: string, options?: CallOptions): Promise<WebhookEndpoint> {
    const res = await call(
      this.ctx,
      EngineWebhookEndpointService.method.getWebhookEndpoint,
      () => this.client.getWebhookEndpoint({ endpointId }, options),
      options,
    );
    return endpointFromProto(res.endpoint);
  }

  /** Change what is given; what is left out stays. */
  async update(
    endpointId: string,
    params: UpdateWebhookEndpointParams,
    options?: CallOptions,
  ): Promise<WebhookEndpoint> {
    const res = await call(
      this.ctx,
      EngineWebhookEndpointService.method.updateWebhookEndpoint,
      () =>
        this.client.updateWebhookEndpoint(
          {
            endpointId,
            url: params.url,
            description: params.description,
            eventTypes: params.eventTypes ? { eventTypes: params.eventTypes } : undefined,
            enabled: params.enabled,
          },
          options,
        ),
      options,
    );
    return endpointFromProto(res.endpoint);
  }

  /** Delete an endpoint, its secrets and its delivery log. */
  async delete(endpointId: string, options?: CallOptions): Promise<void> {
    await call(
      this.ctx,
      EngineWebhookEndpointService.method.deleteWebhookEndpoint,
      () => this.client.deleteWebhookEndpoint({ endpointId }, options),
      options,
    );
  }

  /**
   * Give an endpoint a new secret. The previous one keeps signing for
   * `overlapMs` (a day by default, 0 to retire it at once): until then every
   * delivery carries both signatures, so pass both secrets to verifyWebhook
   * while you switch.
   */
  async rotateSecret(
    endpointId: string,
    params: { overlapMs?: number } = {},
    options?: CallOptions,
  ): Promise<{ secret: string; previousExpiresAt: Date | undefined }> {
    const res = await call(
      this.ctx,
      EngineWebhookEndpointService.method.rotateWebhookEndpointSecret,
      () => this.client.rotateWebhookEndpointSecret({ endpointId, overlap: msToDuration(params.overlapMs) }, options),
      options,
    );
    return { secret: res.secret, previousExpiresAt: toDate(res.previousExpireTime) };
  }

  /** One page of an endpoint's deliveries, newest first, with their latest attempts. */
  async listDeliveries(
    endpointId: string,
    params: { status?: WebhookDeliveryStatus; pageSize?: number; pageToken?: string } = {},
    options?: CallOptions,
  ): Promise<{ deliveries: WebhookDelivery[]; nextPageToken: string }> {
    const status =
      params.status === undefined
        ? WebhookDeliveryStatusPb.UNSPECIFIED
        : (Number(Object.entries(DELIVERY_STATUS).find(([, v]) => v === params.status)?.[0]) as WebhookDeliveryStatusPb);
    const res = await call(
      this.ctx,
      EngineWebhookEndpointService.method.listWebhookDeliveries,
      () =>
        this.client.listWebhookDeliveries(
          { endpointId, status, pageSize: params.pageSize ?? 0, pageToken: params.pageToken ?? "" },
          options,
        ),
      options,
    );
    return { deliveries: res.deliveries.map(deliveryFromProto), nextPageToken: res.nextPageToken };
  }

  /** Send a settled delivery again, with the same webhook-id. */
  async redeliver(deliveryId: string, options?: CallOptions): Promise<WebhookDelivery> {
    const res = await call(
      this.ctx,
      EngineWebhookEndpointService.method.redeliverWebhookDelivery,
      () => this.client.redeliverWebhookDelivery({ deliveryId }, options),
      options,
    );
    return deliveryFromProto(res.delivery);
  }
}
