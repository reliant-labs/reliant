// Copyright (c) 2026 Reliant Labs

import { afterEach, describe, expect, it } from "vitest";
import { answerForThisTab, openInAnotherTab } from "../openTabs";

describe("openInAnotherTab", () => {
  const stops: Array<() => void> = [];
  const tab = (path: string, id?: string) => stops.push(answerForThisTab(() => path, id));
  afterEach(() => stops.splice(0).forEach((stop) => stop()));

  it("is so when another tab shows the chat, not when it shows another or only this tab does", async () => {
    tab("/c/c1"); // this tab
    tab("/c/c2", "other");
    expect(await openInAnotherTab("c1")).toBe(false);
    expect(await openInAnotherTab("c2")).toBe(true);
  });
});
