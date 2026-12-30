const clip = (value: string) => {
  const line = value.replace(/\s+/g, " ").trim();
  return line.length > 160 ? `${line.slice(0, 159)}…` : line;
};

/** Read only web-style label fields from the server's input skeleton. Never show a raw payload as a title. */
export function activityStepLabel(name: string, input?: string): string | undefined {
  if (!input || input.length > 64_000) return undefined;
  let value: unknown;
  try {
    value = JSON.parse(input);
  } catch {
    return undefined;
  }
  if (!value || typeof value !== "object" || Array.isArray(value)) return undefined;
  const fields = value as Record<string, unknown>;
  const get = (...keys: string[]) => {
    for (const key of keys) {
      const item = fields[key];
      if (typeof item === "string" && item.trim()) return clip(item);
    }
  };
  const tool = name.toLowerCase().split(/[/:]/).at(-1);
  const description = get("description", "Description");
  switch (tool) {
    case "shell":
    case "run_command":
      return description ?? get("command", "Command");
    case "view":
    case "read":
    case "write":
    case "edit": {
      const path = get("file_path", "filePath", "FilePath", "path");
      const file = path?.split(/[/\\]/).filter(Boolean).at(-1);
      if (!file) return description;
      const verb = tool === "write" ? "Wrote" : tool === "edit" ? "Edited" : "Read";
      return `${verb} ${file}`;
    }
    case "grep":
    case "glob":
    case "websearch": {
      const query = get("query", "pattern");
      return description ?? (query ? `Searched for ${query}` : undefined);
    }
    case "spawn": {
      const title = get("title", "name");
      return title ? `Started ${title}` : description;
    }
    case "spawn_send": {
      const subject = get("subject");
      return subject ? `Messaged sub-agent: ${subject}` : description;
    }
    default:
      return description ?? get("title", "subject");
  }
}
