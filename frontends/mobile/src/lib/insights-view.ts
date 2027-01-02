import { useRememberedView } from "./remembered-view";

/** Web's ranges for these numbers; 30 days is the longest the server reads. */
export const INSIGHTS_RANGES = [1, 7, 30] as const;
export type InsightsDays = (typeof INSIGHTS_RANGES)[number];

/** What the person last looked at. Names, which may be gone by now. */
export type InsightsView = { app?: string; environment?: string; days: InsightsDays };

const name = (value: unknown) => (typeof value === "string" && value ? value : undefined);

export function parseInsightsView(raw: string | null): InsightsView {
  let value: Partial<Record<keyof InsightsView, unknown>> | null = null;
  try {
    value = JSON.parse(raw ?? "null");
  } catch {
    /* Unreadable is the same as never chosen. */
  }
  return {
    app: name(value?.app),
    environment: name(value?.environment),
    days: INSIGHTS_RANGES.find((days) => days === value?.days) ?? 7,
  };
}

export const useInsightsView = (subject: string, orgId: string) =>
  useRememberedView("insights-view", subject, orgId, parseInsightsView);
