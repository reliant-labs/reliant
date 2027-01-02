/** A chat's transcript as a Markdown file, the same from web and mobile. */
import { CONTENT_BLOCK, MESSAGE_ROLE, type TranscriptBlock } from "./transcript-message";

export interface ExportMessage {
  role: number;
  createdAt?: string;
  sender?: { title: string };
  contentBlocks?: readonly (TranscriptBlock & { bodyElided?: boolean; truncated?: boolean })[];
}

export interface ExportToolBodies {
  /** The whole bodies of the elided blocks, by block id. */
  bodies: Readonly<Record<string, { input?: string; content?: string }>>;
  /** The whole content of the truncated (not elided) results, by tool call id. */
  fullResults: ReadonlyMap<string, string>;
}

/**
 * The tool bodies an export has to read before it is written. A stub read holds
 * finished calls' inputs as skeletons and their results as stubs (bodyElided),
 * and large results are previews (truncated): the export gets them whole.
 * Elided thinking stays out, as it is out of the UI.
 */
export function missingToolBodies(messages: readonly ExportMessage[]): {
  elidedBlockIds: string[];
  truncatedCallIds: string[];
} {
  const elidedBlockIds: string[] = [];
  const truncatedCallIds: string[] = [];
  for (const message of messages) {
    for (const block of message.contentBlocks || []) {
      if (block.type !== CONTENT_BLOCK.TOOL_CALL && block.type !== CONTENT_BLOCK.TOOL_RESULT) continue;
      if (block.bodyElided) {
        if (!block.id) throw new Error("A tool call's details were left out and cannot be read");
        elidedBlockIds.push(block.id);
      } else if (block.type === CONTENT_BLOCK.TOOL_RESULT && block.truncated && block.toolCallId) {
        truncatedCallIds.push(block.toolCallId);
      }
    }
  }
  return { elidedBlockIds, truncatedCallIds };
}

export function chatMarkdown({
  title,
  workspaceName,
  messages,
  bodies,
  fullResults,
}: {
  title?: string;
  workspaceName?: string | null;
  messages: readonly ExportMessage[];
} & ExportToolBodies): string {
  let markdown = `# ${title || "Chat Export"}\n\n`;
  markdown += `Exported: ${new Date().toLocaleString()}\n`;
  if (workspaceName) {
    markdown += `Workspace: ${workspaceName}\n`;
  }
  markdown += `\n---\n\n`;

  for (const message of messages) {
    const role = message.sender
      ? `Message from ${message.sender.title || "another agent"}`
      : message.role === MESSAGE_ROLE.USER ? "User" : "Assistant";
    const timestamp = new Date(message.createdAt || "").toLocaleString();
    markdown += `## ${role} - ${timestamp}\n\n`;

    for (const block of message.contentBlocks || []) {
      if (block.type === CONTENT_BLOCK.TEXT && block.content) {
        markdown += `${block.content}\n\n`;
      } else if (block.type === CONTENT_BLOCK.TOOL_CALL) {
        markdown += `**Tool Call:** ${block.toolName}\n\n`;
        const input = block.bodyElided && block.id ? bodies[block.id]?.input : block.input;
        if (input) {
          try {
            const parsed = JSON.parse(input);
            markdown += `\`\`\`json\n${JSON.stringify(parsed, null, 2)}\n\`\`\`\n\n`;
          } catch {
            markdown += `\`\`\`\n${input}\n\`\`\`\n\n`;
          }
        }
      } else if (block.type === CONTENT_BLOCK.TOOL_RESULT) {
        markdown += `**Tool Result:** ${block.toolName || "Unknown"}\n\n`;
        const content = block.bodyElided && block.id
          ? bodies[block.id]?.content
          : (block.toolCallId && fullResults.get(block.toolCallId)) || block.content;
        if (content) {
          markdown += `${content}\n\n`;
        }
      }
    }

    markdown += `---\n\n`;
  }
  return markdown;
}

/** A file name any system takes: the title's letters and digits, and today's date. */
export function chatExportFileName(title: string | undefined): string {
  return `${title?.replace(/[^a-z0-9]/gi, "_") || "chat"}_${new Date().toISOString().split("T")[0]}.md`;
}
