import { beforeEach, expect, it, jest } from "@jest/globals";

import {
  forgetLastConversation,
  loadLastConversation,
  saveLastConversation,
} from "../src/lib/last-conversation";

const mockStore = new Map<string, string>();
const mockRemove = jest.fn<(key: string) => Promise<void>>();
jest.mock("expo-secure-store", () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 0,
  getItemAsync: async (key: string) => mockStore.get(key) ?? null,
  setItemAsync: async (key: string, value: string) => void mockStore.set(key, value),
  deleteItemAsync: (key: string) => mockRemove(key),
}));

beforeEach(() => {
  mockStore.clear();
  mockRemove.mockReset().mockImplementation(async (key) => void mockStore.delete(key));
});

it("forgets the remembered chat only when it is the one put away", async () => {
  await saveLastConversation("me", "one");
  await saveLastConversation("someone-else", "one");
  await forgetLastConversation("me", "two");
  expect(await loadLastConversation("me")).toBe("one");
  expect(mockRemove).not.toHaveBeenCalled();
  await forgetLastConversation("me", "one");
  expect(await loadLastConversation("me")).toBeNull();
  expect(await loadLastConversation("someone-else")).toBe("one");
});

it("does not fail when the store cannot delete", async () => {
  await saveLastConversation("me", "one");
  mockRemove.mockRejectedValueOnce(new Error("locked"));
  await expect(forgetLastConversation("me", "one")).resolves.toBeUndefined();
});
