// Copyright (c) 2026 Reliant Labs

import { createClient, type Interceptor } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { ApprovalService } from "../../../gen/reliant/v1/approval_pb";
import { ChatService } from "../../../gen/reliant/v1/chat_pb";
import { FileSystemService } from "../../../gen/reliant/v1/filesystem_pb";
import { InboxService } from "../../../gen/reliant/v1/inbox_pb";
import { LightToolService } from "../../../gen/reliant/v1/light_tool_pb";
import { MemoryService } from "../../../gen/reliant/v1/memory_pb";
import { PullRequestRecordService } from "../../../gen/reliant/v1/pull_request_record_pb";
import { ProjectService } from "../../../gen/reliant/v1/project_pb";
import { SharingService } from "../../../gen/reliant/v1/sharing_pb";
import { QuestionService } from "../../../gen/reliant/v1/question_pb";

/** The app's Connect clients, as the signed-in test user (a dev bearer token). */
export function liveClients() {
  const bearer: Interceptor = (next) => async (req) => {
    // forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test credential from the runner, never bundled
    req.header.set("Authorization", `Bearer ${process.env.VOICE_E2E_TOKEN}`);
    return next(req);
  };
  // forge:lint-disable-next-line forgeconv-frontend-process-env: Node-only live test endpoint from the runner, never bundled
  const transport = createConnectTransport({ baseUrl: process.env.VOICE_E2E_API_URL!, interceptors: [bearer] });
  const chat = createClient(ChatService, transport);
  const projects = createClient(ProjectService, transport);
  return {
    chat,
    projects,
    sharing: createClient(SharingService, transport),
    light: createClient(LightToolService, transport),
    tools: {
      chat,
      projects,
      inbox: createClient(InboxService, transport),
      memory: createClient(MemoryService, transport),
      pullRequests: createClient(PullRequestRecordService, transport),
      files: createClient(FileSystemService, transport),
    },
    questions: createClient(QuestionService, transport),
    approvals: createClient(ApprovalService, transport),
  };
}
