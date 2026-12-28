import { createAttemptIds, createReliantClient } from "@reliantlabs/sdk/client";
import { randomUUID } from "expo-crypto";
import { AppState } from "react-native";

import { ChatService } from "../gen/reliant/v1/chat_pb";
import { ProjectService } from "../gen/reliant/v1/project_pb";
import { transport } from "./connect";

const client = createReliantClient({
  transport,
  wake: {
    isVisible: () => AppState.currentState === "active",
    subscribe({ visibilityChange }) {
      const listener = AppState.addEventListener("change", visibilityChange);
      return () => listener.remove();
    },
  },
});

export const chats = client.service(ChatService);
export const projects = client.service(ProjectService);
export const openConversation = (chatId: string) =>
  client.chat({ chatId, toolBodies: "stub", attemptIds: createAttemptIds(randomUUID) });
