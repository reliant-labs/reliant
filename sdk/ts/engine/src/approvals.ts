// engine.approvals: what your runs are waiting on a person for (an
// `approval` step, an agent's question), and your end user's answer to each,
// given inside your own product.
//
// WHO MAY CALL WHAT (D4): the app key lists pending items, for every end user
// or one; deciding an approval and answering a question take an END-USER
// SESSION TOKEN (engine.endUsers.createSessionToken with `approvals:decide`
// or `questions:answer`), and only for that end user's runs. The app key's
// decide and answer are refused with `end_user_session_required`
// ({@link EndUserSessionRequiredError}): an automated credential never
// approves its own run.

import type { JsonObject } from "@bufbuild/protobuf";
import { createClient, type Client, type Transport } from "@connectrpc/connect";
import {
  ApprovalKind as ApprovalKindPb,
  Decider as DeciderPb,
  Decision as DecisionPb,
  EngineApprovalService,
  type PendingItem as PendingItemPb,
} from "./gen/reliant/engine/v1/approval_pb.js";
import { call, type CallContext, type CallOptions } from "./call.js";
import { toDate } from "./convert.js";
import { missingField } from "./errors.js";

/** What an end user decided about an approval. */
export type Decision = "approve" | "deny";

/** What an approval asks about: a workflow's `approval` step, or one tool call an agent wants to make. */
export type ApprovalKind = "workflow_step" | "tool_call" | "unspecified";

/**
 * Who may decide an approval (the workflow's `approval.decider`): the run's
 * end user, through Engine (the default), or a member of your organization in
 * the Reliant app, which `decide` refuses (`org_member_decider_required`).
 */
export type Decider = "end_user" | "org_member" | "unspecified";

/** An approval a run is waiting on. */
export interface PendingApproval {
  type: "approval";
  /** What decide takes. */
  id: string;
  runId: string;
  /** Your id of the run's end user; empty when none. */
  endUser: string;
  /** What the approver is asked to decide (the step's `title`). */
  title: string;
  kind: ApprovalKind;
  decider: Decider;
  /** Shared by the approvals one step raised together; empty when raised alone. Each is decided on its own. */
  batchId: string;
  createdAt: Date | undefined;
}

/** A question a run's agent asked, and is waiting on unless `async`. */
export interface PendingQuestion {
  type: "question";
  /** What answer takes. */
  id: string;
  runId: string;
  /** Your id of the run's end user; empty when none. */
  endUser: string;
  /** The workflow step that asked it. */
  nodeId: string;
  /** The question as it was asked (an ask_user call's questions and their options). */
  details: JsonObject | undefined;
  /** Set when the asker did not wait for the answer. */
  async: boolean;
  createdAt: Date | undefined;
}

/** One thing a run is waiting on. Narrow it by `type`. */
export type PendingItem = PendingApproval | PendingQuestion;

export interface ListPendingParams {
  /** Only this end user's runs (your id for them). A session token always lists only its own. */
  endUser?: string;
  /** Only this run. */
  runId?: string;
  /** 50 when left out, at most 200. */
  pageSize?: number;
  pageToken?: string;
}

export interface PendingPage {
  /** Oldest first. */
  items: PendingItem[];
  /** Pass as pageToken for the next page; empty on the last. */
  nextPageToken: string;
}

export interface DecideParams {
  decision: Decision;
  /** Your end user's reason, recorded with the decision. A denial's comment is what the run's agent is told. */
  comment?: string;
  /** Names this decision for a retry: the same key with a different decision is `idempotency_key_reused`. */
  idempotencyKey?: string;
}

/** A recorded decision. */
export interface DecideResult {
  approvalId: string;
  decision: Decision;
  comment: string;
  decidedAt: Date | undefined;
  /** Set when the approval was already decided this way, and nothing changed. */
  replayed: boolean;
}

export interface AnswerParams {
  /**
   * The answer: for an ask_user question,
   * `{ answers: [{ question, selected: [...], freetext }] }`; for a free-form
   * reply, `{ reply: "..." }`.
   */
  response: JsonObject;
  /** Names this answer for a retry: the same key with a different response is `idempotency_key_reused`. */
  idempotencyKey?: string;
}

/** A recorded answer. */
export interface AnswerResult {
  questionId: string;
  answeredAt: Date | undefined;
  /** Set when the question was already answered with this response, and nothing changed. */
  replayed: boolean;
}

const KIND_NAMES: Record<ApprovalKindPb, ApprovalKind> = {
  [ApprovalKindPb.UNSPECIFIED]: "unspecified",
  [ApprovalKindPb.WORKFLOW_STEP]: "workflow_step",
  [ApprovalKindPb.TOOL_CALL]: "tool_call",
};

const DECIDER_NAMES: Record<DeciderPb, Decider> = {
  [DeciderPb.UNSPECIFIED]: "unspecified",
  [DeciderPb.END_USER]: "end_user",
  [DeciderPb.ORG_MEMBER]: "org_member",
};

const DECISIONS: Record<Decision, DecisionPb> = {
  approve: DecisionPb.APPROVE,
  deny: DecisionPb.DENY,
};

export function pendingItemFromProto(it: PendingItemPb): PendingItem {
  switch (it.item.case) {
    case "approval": {
      const a = it.item.value;
      return {
        type: "approval",
        id: a.approvalId,
        runId: a.runId,
        endUser: a.endUser,
        title: a.title,
        kind: KIND_NAMES[a.kind] ?? "unspecified",
        decider: DECIDER_NAMES[a.decider] ?? "unspecified",
        batchId: a.batchId,
        createdAt: toDate(a.createTime),
      };
    }
    case "question": {
      const q = it.item.value;
      return {
        type: "question",
        id: q.questionId,
        runId: q.runId,
        endUser: q.endUser,
        nodeId: q.nodeId,
        details: q.details,
        async: q.async,
        createdAt: toDate(q.createTime),
      };
    }
    default:
      throw missingField("item");
  }
}

export class ApprovalsClient {
  private readonly client: Client<typeof EngineApprovalService>;

  constructor(
    transport: Transport,
    private readonly ctx: CallContext,
  ) {
    this.client = createClient(EngineApprovalService, transport);
  }

  /**
   * One page of the approvals and questions your runs are waiting on, oldest
   * first. With the app key, every end user's (or `endUser`'s); with a
   * session token, its own end user's only.
   */
  async listPending(params: ListPendingParams = {}, options?: CallOptions): Promise<PendingPage> {
    const res = await call(
      this.ctx,
      EngineApprovalService.method.listPending,
      () =>
        this.client.listPending(
          {
            endUser: params.endUser,
            runId: params.runId,
            pageSize: params.pageSize ?? 0,
            pageToken: params.pageToken ?? "",
          },
          options,
        ),
      options,
    );
    return { items: res.items.map(pendingItemFromProto), nextPageToken: res.nextPageToken };
  }

  /** Every pending item the filters select, page by page. */
  async *listAllPending(
    params: Omit<ListPendingParams, "pageToken"> = {},
    options?: CallOptions,
  ): AsyncGenerator<PendingItem> {
    let pageToken = "";
    do {
      const page = await this.listPending({ ...params, pageToken }, options);
      yield* page.items;
      pageToken = page.nextPageToken;
    } while (pageToken);
  }

  /**
   * Approve or deny one pending approval, as the end user of this client's
   * session token (which needs `approvals:decide`). The run resumes as it
   * would after a decision in the Reliant app.
   *
   * Safe to retry, and retried automatically: deciding again the same way
   * returns the recorded decision with `replayed` set. Deciding it otherwise,
   * or one that expired or whose run ended, is `approval_not_pending`; an
   * approval of another end user is `not_found`.
   */
  async decide(approvalId: string, params: DecideParams, options?: CallOptions): Promise<DecideResult> {
    const res = await call(
      this.ctx,
      EngineApprovalService.method.decide,
      () =>
        this.client.decide(
          {
            approvalId,
            decision: DECISIONS[params.decision],
            comment: params.comment,
            idempotencyKey: params.idempotencyKey,
          },
          options,
        ),
      options,
      params.idempotencyKey,
    );
    const d = res.decision;
    if (!d) throw missingField("decision");
    return {
      approvalId: d.approvalId,
      decision: d.decision === DecisionPb.DENY ? "deny" : "approve",
      comment: d.comment,
      decidedAt: toDate(d.decideTime),
      replayed: res.replayed,
    };
  }

  /**
   * Answer one pending question, as the end user of this client's session
   * token (which needs `questions:answer`). Safe to retry, and retried
   * automatically: the same response again returns the recorded answer with
   * `replayed` set; a different response to an answered question is
   * `question_not_pending`.
   */
  async answer(questionId: string, params: AnswerParams, options?: CallOptions): Promise<AnswerResult> {
    const res = await call(
      this.ctx,
      EngineApprovalService.method.answer,
      () =>
        this.client.answer(
          { questionId, response: params.response, idempotencyKey: params.idempotencyKey },
          options,
        ),
      options,
      params.idempotencyKey,
    );
    return { questionId: res.questionId, answeredAt: toDate(res.answerTime), replayed: res.replayed };
  }
}
