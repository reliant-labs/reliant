// Copyright (c) 2026 Reliant Labs

import { createClient, type Interceptor } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { ApprovalService } from "../../../gen/reliant/v1/approval_pb";
import { ChatService } from "../../../gen/reliant/v1/chat_pb";
import { ProjectService } from "../../../gen/reliant/v1/project_pb";
import { QuestionService } from "../../../gen/reliant/v1/question_pb";

/** The app's Connect clients, as the signed-in test user (a dev bearer token). */
export function liveClients() {
  const bearer: Interceptor = (next) => async (req) => {
    req.header.set("Authorization", `Bearer ${process.env.VOICE_E2E_TOKEN}`);
    return next(req);
  };
  const transport = createConnectTransport({ baseUrl: process.env.VOICE_E2E_API_URL!, interceptors: [bearer] });
  return {
    chat: createClient(ChatService, transport),
    projects: createClient(ProjectService, transport),
    questions: createClient(QuestionService, transport),
    approvals: createClient(ApprovalService, transport),
  };
}
