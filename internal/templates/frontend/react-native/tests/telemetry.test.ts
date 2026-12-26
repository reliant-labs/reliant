import { afterAll, beforeEach, expect, jest, test } from "@jest/globals";

import { initNativeTelemetry } from "../src/lib/telemetry";

const flush = jest.fn(() => Promise.resolve());
const reportError = jest.fn();
const reportFatal = jest.fn();
const mockCreate = jest.fn((_options: unknown) => ({ flush, reportError, reportFatal }));
let change: ((state: string) => void) | undefined;
const previous = jest.fn();
let handler: ((error: unknown, fatal?: boolean) => void) | undefined;

jest.mock("@reliantlabs/forge-web-runtime/native-telemetry", () => ({
  createNativeTelemetry: (options: unknown) => mockCreate(options),
}));
jest.mock("expo-application", () => ({
  nativeApplicationVersion: "1.2",
  nativeBuildVersion: "42",
}));
jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));
jest.mock("react-native", () => ({
  AppState: {
    addEventListener: (_event: string, callback: (state: string) => void) => {
      change = callback;
    },
  },
}));

type TestGlobal = typeof globalThis & {
  __forgeNativeTelemetryInitialized?: boolean;
  ErrorUtils?: unknown;
};
const root = globalThis as TestGlobal;
const env = process.env;
beforeEach(() => {
  jest.clearAllMocks();
  process.env = { ...env };
  delete process.env.JEST_WORKER_ID;
  delete root.__forgeNativeTelemetryInitialized;
  root.ErrorUtils = {
    getGlobalHandler: () => previous,
    setGlobalHandler: (value: typeof handler) => {
      handler = value;
    },
  };
  change = undefined;
  handler = undefined;
});
afterAll(() => {
  process.env = env;
});

test("empty, off and Jest never initialize", () => {
  const config = { endpoint: "", serviceName: undefined, environment: undefined };
  initNativeTelemetry(config);
  initNativeTelemetry({ ...config, endpoint: "off" });
  process.env.JEST_WORKER_ID = "1";
  initNativeTelemetry({ ...config, endpoint: "https://example.test/v1/logs" });
  expect(mockCreate).not.toHaveBeenCalled();
});

test("starts once, chains errors and flushes on background", () => {
  const config = {
    endpoint: "https://example.test/v1/logs",
    serviceName: "client",
    environment: "staging",
  };
  initNativeTelemetry(config);
  initNativeTelemetry(config);
  expect(mockCreate).toHaveBeenCalledTimes(1);
  expect(mockCreate).toHaveBeenCalledWith(
    expect.objectContaining({
      endpoint: "https://example.test/v1/logs",
      serviceName: "client",
      version: "1.2",
      build: "42",
      environment: "staging",
    }),
  );
  const error = new Error("test");
  handler?.(error, false);
  handler?.(error, true);
  expect(reportError).toHaveBeenCalledWith(error);
  expect(reportFatal).toHaveBeenCalledWith(error);
  expect(previous).toHaveBeenCalledTimes(2);
  change?.("active");
  expect(flush).toHaveBeenCalledTimes(1);
  change?.("background");
  expect(flush).toHaveBeenCalledTimes(2);
});
