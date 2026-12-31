// The same fixed-clock example is exercised by both frontend test runners.
export const timingFixture = {
  parts: ["2026-01-01T00:00:05Z", "2026-01-01T00:00:12Z"],
  events: ["2026-01-01T00:00:02Z", "2026-01-01T00:00:35Z"],
  completions: ["2026-01-01T00:00:25Z", "2026-01-01T00:01:07Z"],
  now: Date.parse("2026-01-01T00:01:42Z"),
};
