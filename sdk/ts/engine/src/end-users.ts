// engine.endUsers: your own users, as Engine knows them, and the session
// tokens your frontend acts for one of them with. Every call here is the app
// key's: run them on your backend.

import { createClient, type Client, type Transport } from "@connectrpc/connect";
import { EngineEndUserService, type EndUser as EndUserPb } from "./gen/reliant/engine/v1/end_user_pb.js";
import { call, type CallContext, type CallOptions } from "./call.js";
import { msToDuration, toDate } from "./convert.js";
import { missingField } from "./errors.js";

/** One of your end users. */
export interface EndUser {
  /** Reliant's id for it. */
  id: string;
  /** Your id for it, unique in your organization. */
  externalId: string;
  displayName: string | undefined;
  /** Your tags (plan, region, ...). Never a security boundary. */
  metadata: Record<string, string>;
  createdAt: Date | undefined;
  updatedAt: Date | undefined;
}

/**
 * Names an end user: your id for it (a string, or `{ externalId }`), or
 * Reliant's (`{ id }`).
 */
export type EndUserRef = string | { externalId: string } | { id: string };

/** What a session token may do, all limited to its end user's runs. */
export type SessionScope = "runs:read" | "approvals:decide" | "questions:answer";

export interface SessionToken {
  /** The `rlat_` secret. Hand it to your frontend; it is returned only once. */
  token: string;
  expiresAt: Date | undefined;
  scopes: SessionScope[];
  /** Reliant's id of the end user it is bound to. */
  endUserId: string;
  /** Names the token without its secret. */
  tokenId: string;
}

function endUserFromProto(u: EndUserPb | undefined): EndUser {
  if (!u) throw missingField("end_user");
  return {
    id: u.id,
    externalId: u.externalId,
    displayName: u.displayName,
    metadata: { ...u.metadata },
    createdAt: toDate(u.createdAt),
    updatedAt: toDate(u.updatedAt),
  };
}

function ref(r: EndUserRef) {
  if (typeof r === "string") return { case: "externalId" as const, value: r };
  if ("id" in r) return { case: "endUserId" as const, value: r.id };
  return { case: "externalId" as const, value: r.externalId };
}

export class EndUsersClient {
  private readonly client: Client<typeof EngineEndUserService>;

  constructor(
    transport: Transport,
    private readonly ctx: CallContext,
  ) {
    this.client = createClient(EngineEndUserService, transport);
  }

  /**
   * Create the end user with this external id, or replace its display name and
   * metadata (left out clears them). A run naming a new end user creates it
   * too, so this is only for the name and tags.
   */
  async upsert(
    externalId: string,
    params: { displayName?: string; metadata?: Record<string, string> } = {},
    options?: CallOptions,
  ): Promise<{ endUser: EndUser; created: boolean }> {
    const res = await call(
      this.ctx,
      EngineEndUserService.method.upsertEndUser,
      () =>
        this.client.upsertEndUser(
          { externalId, displayName: params.displayName, metadata: params.metadata ?? {} },
          options,
        ),
      options,
    );
    return { endUser: endUserFromProto(res.endUser), created: res.created };
  }

  async get(endUser: EndUserRef, options?: CallOptions): Promise<EndUser> {
    const res = await call(
      this.ctx,
      EngineEndUserService.method.getEndUser,
      () => this.client.getEndUser({ endUser: ref(endUser) }, options),
      options,
    );
    return endUserFromProto(res.endUser);
  }

  /** One page of your end users, by external id. */
  async list(
    params: { pageSize?: number; pageToken?: string } = {},
    options?: CallOptions,
  ): Promise<{ endUsers: EndUser[]; nextPageToken: string }> {
    const res = await call(
      this.ctx,
      EngineEndUserService.method.listEndUsers,
      () => this.client.listEndUsers({ pageSize: params.pageSize ?? 0, pageToken: params.pageToken ?? "" }, options),
      options,
    );
    return { endUsers: res.endUsers.map(endUserFromProto), nextPageToken: res.nextPageToken };
  }

  /**
   * Delete an end user. Its session tokens stop working at once. Its chats,
   * runs and files stay with the app and keep that end user's limits. Runs and
   * pending items still name it by your id; usage rows still carry Reliant's
   * id, which can no longer be looked up.
   */
  async delete(endUser: EndUserRef, options?: CallOptions): Promise<{ endUserId: string; revokedTokens: number }> {
    const res = await call(
      this.ctx,
      EngineEndUserService.method.deleteEndUser,
      () => this.client.deleteEndUser({ endUser: ref(endUser) }, options),
      options,
    );
    return { endUserId: res.endUserId, revokedTokens: Number(res.revokedTokens) };
  }

  /**
   * Mint a session token for one end user: what your frontend (a browser)
   * calls Engine with instead of the app key. It reaches only that end user's
   * runs, carries only `scopes`, and lives `ttlMs` (at most an hour, the
   * default). Never retried automatically: each call mints a token.
   */
  async createSessionToken(
    endUser: EndUserRef,
    params: { scopes: SessionScope[]; ttlMs?: number },
    options?: CallOptions,
  ): Promise<SessionToken> {
    const res = await call(
      this.ctx,
      EngineEndUserService.method.createSessionToken,
      () =>
        this.client.createSessionToken(
          { endUser: ref(endUser), scopes: params.scopes, ttl: msToDuration(params.ttlMs) },
          options,
        ),
      options,
    );
    return {
      token: res.token,
      expiresAt: toDate(res.expiresAt),
      scopes: res.scopes as SessionScope[],
      endUserId: res.endUserId,
      tokenId: res.tokenId,
    };
  }
}
