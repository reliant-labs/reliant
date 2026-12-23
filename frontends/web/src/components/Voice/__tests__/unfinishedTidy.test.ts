// Copyright (c) 2026 Reliant Labs

import { beforeEach, describe, expect, it, vi } from "vitest";
import { finishTidying, hasUnfinishedTidy, remembered } from "../unfinishedTidy";

const chat = (id: string, user = "u1") => ({ id, title: `Voice call · ${id}`, user });
/** The page closes while it puts the chat away: nothing after that runs. */
const closedDuring = (entry: ReturnType<typeof chat>) => void remembered(entry, () => new Promise(() => undefined));

describe("an empty chat whose page closed before it was put away", () => {
  beforeEach(() => localStorage.clear());

  it("is put away by the next page load, once", async () => {
    closedDuring(chat("c1"));
    closedDuring(chat("c2"));
    const tidy = vi.fn(async () => true);
    await finishTidying("u1", tidy);
    expect(tidy.mock.calls).toEqual([[chat("c1")], [chat("c2")]]);
    await finishTidying("u1", tidy);
    expect(tidy).toHaveBeenCalledTimes(2);
    expect(hasUnfinishedTidy()).toBe(false);
  });

  it("leaves nothing to do when the page saw it through, whatever came of it", async () => {
    expect(await remembered(chat("c1"), async () => false)).toBe(false);
    await expect(remembered(chat("c2"), async () => Promise.reject(new Error("offline")))).rejects.toThrow("offline");
    expect(hasUnfinishedTidy()).toBe(false);
  });

  it("is left alone for another account, and tried only once even when that fails", async () => {
    closedDuring(chat("mine"));
    closedDuring(chat("theirs", "u2"));
    const tidy = vi.fn(async () => Promise.reject(new Error("offline")));
    await finishTidying("u1", tidy);
    await finishTidying("u1", tidy);
    expect(tidy.mock.calls).toEqual([[chat("mine")]]);
    expect(hasUnfinishedTidy()).toBe(true);
  });

  it("ignores storage it cannot read", async () => {
    for (const bad of ["{", "{}", '[null,{"id":1}]']) {
      localStorage.setItem("reliant-voice-unfinished-tidy", bad);
      expect(hasUnfinishedTidy()).toBe(false);
    }
  });
});
