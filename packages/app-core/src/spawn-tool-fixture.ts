/** Shared cases for the web and native spawn classifier regressions. */
export const spawnToolFixture = [
  ["spawn", true],
  ["Spawn", true],
  ["mcp__reliant__spawn", true],
  ["spawn_status", false],
  ["mcp__reliant__spawn_send", false],
  ["view", false],
] as const;
