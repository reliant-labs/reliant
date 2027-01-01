import { expect, it, jest } from "@jest/globals";
import {
  loadRecentMachinePreference,
  recentMachinePreferenceKey,
  saveRecentMachinePreference,
} from "../src/lib/recent-machine-filter-preference";

const mockGet = jest.fn<(key: string) => Promise<string | null>>();
const mockSet = jest.fn<(key: string, value: string) => Promise<void>>();
jest.mock("expo-secure-store", () => ({
  getItemAsync: (key: string) => mockGet(key),
  setItemAsync: (key: string, value: string) => mockSet(key, value),
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 1,
}));
jest.mock("../src/lib/connect", () => ({ apiBaseUrl: "https://example.test" }));

it("isolates durable person and organization keys and defaults on failures", async () => {
  const key = recentMachinePreferenceKey("person", "org");
  expect(key).not.toBe(recentMachinePreferenceKey("other", "org"));
  expect(key).not.toBe(recentMachinePreferenceKey("person", "other"));
  mockGet.mockRejectedValueOnce(new Error("locked"));
  expect(await loadRecentMachinePreference(key)).toBeNull();
  mockGet.mockResolvedValueOnce("invalid");
  expect(await loadRecentMachinePreference(key)).toBeNull();
});

it("serializes writes and waits for them before reading", async () => {
  let finish!: () => void;
  mockSet.mockImplementationOnce(
    () =>
      new Promise<void>((resolve) => {
        finish = resolve;
      }),
  );
  mockSet.mockResolvedValue(undefined);
  mockGet.mockResolvedValue('["b"]');
  const key = recentMachinePreferenceKey("person", "org");
  saveRecentMachinePreference(key, ["a"]);
  saveRecentMachinePreference(key, ["b"]);
  const read = loadRecentMachinePreference(key);
  await Promise.resolve();
  await Promise.resolve();
  expect(mockSet).toHaveBeenCalledTimes(1);
  finish();
  expect(await read).toEqual(["b"]);
  expect(mockSet.mock.calls.map((call) => call[1])).toEqual(['["a"]', '["b"]']);
});
