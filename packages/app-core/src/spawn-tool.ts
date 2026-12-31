/** A spawn is surfaced separately; status checks and messages remain routine work. */
export const SPAWN_TOOLS = ["spawn"] as const;

export function isSpawnTool(toolName: string): boolean {
  const lower = toolName.toLowerCase();
  const baseName = lower.startsWith("mcp__") ? lower.split("__").pop() || lower : lower;
  return SPAWN_TOOLS.includes(baseName as (typeof SPAWN_TOOLS)[number]);
}
