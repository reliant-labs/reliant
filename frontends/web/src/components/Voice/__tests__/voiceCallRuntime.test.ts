// Copyright (c) 2026 Reliant Labs

/** The app's runtime at page load: it finishes putting away the empty chats a closed page had left. */

import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useAuthStore } from "../../../store/authStore";

const putAwayIfEmpty = vi.fn<(deps: unknown, id: string, title: string) => Promise<boolean>>();
vi.mock("../emptyChat", () => ({ putAwayIfEmpty: (...args: [unknown, string, string]) => putAwayIfEmpty(...args) }));

beforeEach(() => {
  vi.useFakeTimers();
  localStorage.setItem("reliant-voice-unfinished-tidy", JSON.stringify([{ id: "c1", title: "Voice call", user: "u1" }]));
});
afterEach(() => {
  vi.useRealTimers();
  localStorage.clear();
});

it("a call started in a chat an earlier page left, while it is put away, waits for that", async () => {
  let done!: (gone: boolean) => void;
  putAwayIfEmpty.mockImplementation(() => new Promise((resolve) => (done = resolve)));
  await import("../voiceCallRuntime");
  const { configureVoiceCall, useVoiceCallStore } = await import("../voiceCallStore");
  const sessionUrl = vi.fn(() => null); // the first thing a call that goes ahead asks for
  configureVoiceCall({ sessionUrl } as unknown as Parameters<typeof configureVoiceCall>[0]);
  useAuthStore.setState({ user: { id: "u1" } as NonNullable<ReturnType<typeof useAuthStore.getState>["user"]> });
  await vi.advanceTimersByTimeAsync(10_000);
  expect(putAwayIfEmpty.mock.calls.map(([, id]) => id)).toEqual(["c1"]);

  const call = useVoiceCallStore.getState().start({ projectId: "p1", projectName: "x", continueChatId: "c1" });
  await vi.advanceTimersByTimeAsync(0);
  expect(sessionUrl).not.toHaveBeenCalled();
  done(false);
  await call;
  expect(sessionUrl).toHaveBeenCalledTimes(1);
});
