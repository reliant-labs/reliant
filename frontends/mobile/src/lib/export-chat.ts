import {
  chatExportFileName,
  chatMarkdown,
  missingToolBodies,
} from "@reliantlabs/app-core/chat-markdown";
import { fetchContentBlockBodies } from "@reliantlabs/sdk/client";
import { Directory, File, Paths } from "expo-file-system";
import { Share } from "react-native";

import { ToolBodyMode, type Chat } from "../gen/reliant/v1/chat_pb";
import { chats } from "./chats";

// Room for the date and extension within a file name's 255 bytes.
const MAX_TITLE = 120;
const RESULTS_AT_ONCE = 6;

/** The results an older server sent as previews, whole. */
async function readFullResults(chatId: string, callIds: string[], signal: AbortSignal) {
  const ids = [...new Set(callIds)];
  const results = new Map<string, string>();
  for (let start = 0; start < ids.length; start += RESULTS_AT_ONCE) {
    await Promise.all(
      ids.slice(start, start + RESULTS_AT_ONCE).map(async (toolCallId) => {
        const { content } = await chats.getToolResult({ chatId, toolCallId }, { signal });
        results.set(toolCallId, content);
      }),
    );
  }
  return results;
}

/** The whole conversation as Markdown, as web exports it. Throws rather than leave a part out. */
async function readChatMarkdown(chat: Chat, signal: AbortSignal): Promise<string> {
  const chatId = chat.id;
  // With no page size the server sends every message, not the loaded page.
  const { messages, hasMore } = await chats.listMessages(
    { chatId, toolBodies: ToolBodyMode.STUB },
    { signal },
  );
  if (hasMore) throw new Error("The server sent only part of the conversation");
  const { elidedBlockIds, truncatedCallIds } = missingToolBodies(messages);
  const { bodies, notFound } = await fetchContentBlockBodies(chats, chatId, elidedBlockIds, {
    full: true,
    signal,
  });
  if (notFound.length) throw new Error("Some tool calls' details could not be read");
  const fullResults = await readFullResults(chatId, truncatedCallIds, signal);
  const workspace = chat.generalChat ? undefined : chat.worktree;
  return chatMarkdown({
    title: chat.title,
    workspaceName: workspace?.branch || workspace?.name,
    messages,
    bodies,
    fullResults,
  });
}

/** Write a chat to a temporary file, for shareChatExport to hand over and delete. */
export async function writeChatExport(chat: Chat, signal: AbortSignal): Promise<File> {
  const markdown = await readChatMarkdown(chat, signal);
  if (signal.aborted) throw new Error("Export cancelled");
  const folder = new Directory(Paths.cache, "chat-exports");
  // An export the app was closed on is still here.
  if (folder.exists) folder.delete();
  folder.create({ intermediates: true });
  const file = new File(folder, chatExportFileName(chat.title.slice(0, MAX_TITLE)));
  try {
    file.create();
    await file.write(markdown);
    if (signal.aborted) throw new Error("Export cancelled");
  } catch (error) {
    remove(file);
    throw error;
  }
  return file;
}

/** Open the system share sheet on an export, and delete the file once it closes. */
export async function shareChatExport(file: File): Promise<void> {
  try {
    await Share.share({ url: file.uri });
  } finally {
    remove(file);
  }
}

function remove(file: File) {
  try {
    if (file.exists) file.delete();
  } catch {
    // The next export clears the folder, and the system clears its cache.
  }
}
