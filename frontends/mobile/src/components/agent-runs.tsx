import { useSyncExternalStore } from "react";
import { Text, View } from "react-native";

import type { openConversation } from "../lib/chats";
import { chatSpawns } from "../lib/spawn-activity";
import { usePalette } from "../lib/theme";
import type { OpenAgentThread } from "../lib/use-agent-threads";
import { SpawnActivityRow } from "./spawn-activity";

/** Every agent the chat has started, finished ones included. A tap opens its thread. */
export function AgentRuns({
  session,
  runPaused,
  onOpen,
}: {
  session: ReturnType<typeof openConversation>;
  runPaused: boolean;
  onOpen: OpenAgentThread;
}) {
  const state = useSyncExternalStore(session.subscribe, session.getState);
  const connection = useSyncExternalStore(session.subscribe, session.getConnectionStatus);
  const colors = usePalette();
  const agents = chatSpawns(state, runPaused);
  return (
    <View>
      {connection !== "connected" || state.syncPending ? (
        <Text style={{ color: colors.quiet }}>
          Agent statuses may be out of date while reconnecting.
        </Text>
      ) : null}
      {agents.map((spawn) => (
        <SpawnActivityRow
          key={spawn.id}
          spawn={spawn}
          active
          onOpen={(agent) => onOpen(agent, { listed: true })}
        />
      ))}
      {agents.length || state.syncPending ? null : (
        <Text style={{ color: colors.quiet }}>This chat hasn’t started any agents.</Text>
      )}
    </View>
  );
}
