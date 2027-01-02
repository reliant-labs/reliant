import { MOBILE_SNAPSHOT_MESSAGES } from "@reliantlabs/app-core/chat-snapshot";
import { createAttemptIds, createReliantClient } from "@reliantlabs/sdk/client";
import { onlineManager } from "@tanstack/react-query";
import { randomUUID } from "expo-crypto";
import { AppState } from "react-native";

import { CatalogService } from "../gen/reliant/v1/catalog_pb";
import { ChatService } from "../gen/reliant/v1/chat_pb";
import { InboxService } from "../gen/reliant/v1/inbox_pb";
import { ProjectGroupService } from "../gen/reliant/v1/project_group_pb";
import { ProjectService } from "../gen/reliant/v1/project_pb";
import { PresetService } from "../gen/reliant/v1/preset_pb";
import { RepoService } from "../gen/reliant/v1/repo_pb";
import { RunService } from "../gen/reliant/v1/run_pb";
import { SettingsService } from "../gen/reliant/v1/settings_pb";
import { SharingService } from "../gen/reliant/v1/sharing_pb";
import { WorkflowService } from "../gen/reliant/v1/workflow_pb";
import { WorktreeService } from "../gen/reliant/v1/worktree_pb";
import { connectClient, transportForIdentity } from "./connect";

function openClient() {
  return createReliantClient({
    transport: transportForIdentity(),
    wake: {
      isVisible: () => AppState.currentState === "active",
      subscribe({ visibilityChange, online }) {
        const listener = AppState.addEventListener("change", visibilityChange);
        // A network can recover while the app stays in the foreground. Wake
        // the SDK using the same online signal that resumes query reads.
        const unsubscribe = onlineManager.subscribe((connected) => {
          if (connected) online();
        });
        return () => {
          listener.remove();
          unsubscribe();
        };
      },
    },
  });
}

export const catalog = connectClient(CatalogService);
export const chats = connectClient(ChatService);
export const projects = connectClient(ProjectService);
export const projectGroups = connectClient(ProjectGroupService);
export const presets = connectClient(PresetService);
export const repos = connectClient(RepoService);
export const runs = connectClient(RunService);
export const settings = connectClient(SettingsService);
export const sharing = connectClient(SharingService);
export const workflows = connectClient(WorkflowService);
export const worktrees = connectClient(WorktreeService);
export const inbox = connectClient(InboxService);
export const openConversation = (chatId: string) =>
  openClient().chat({
    chatId,
    snapshotMessages: () => MOBILE_SNAPSHOT_MESSAGES,
    toolBodies: "stub",
    attemptIds: createAttemptIds(randomUUID),
  });
