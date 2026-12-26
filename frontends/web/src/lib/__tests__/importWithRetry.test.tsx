// Copyright (c) 2026 Reliant Labs

/**
 * The chunks the first page needs (the route tree, a fixture pack) over a
 * connection that drops for a moment, and the reload that waits for a call.
 */

import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RouteErrorFallback } from "../../components/ErrorBoundary";
import { configureVoiceCall, resetVoiceCallForTests, useVoiceCallStore } from "../../components/Voice/voiceCallStore";
import { importWithRetry, isChunkFailure, isChunkLoadError, staleChunkModule, StaleBuildError } from "../lazyRoute";

const URL_ = "https://app.reliantlabs.io/assets/routes-CiiTbGZm.js";
const dropped = () => new TypeError(`Failed to fetch dynamically imported module: ${URL_}`);

const reload = vi.fn();
const server = vi.fn<(url: string) => Promise<Response>>();
const offline = () => Promise.reject(new TypeError("Failed to fetch"));

beforeEach(() => {
  vi.useFakeTimers();
  sessionStorage.clear();
  reload.mockReset();
  server.mockReset().mockImplementation(async () => new Response("{}"));
  vi.stubGlobal("fetch", server);
  vi.stubGlobal("location", { ...window.location, href: window.location.href, reload });
});

afterEach(() => {
  resetVoiceCallForTests();
  configureVoiceCall(null);
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

/** What importWithRetry came to, once every wait is over. */
async function outcome<T>(importer: () => Promise<T>): Promise<T | Error> {
  const settled = importWithRetry(importer).catch((error: Error) => error);
  await vi.advanceTimersByTimeAsync(30_000);
  return settled;
}

describe("importWithRetry", () => {
  it("asks for nothing more when the chunk loads", async () => {
    const importer = vi.fn(async () => "routes");
    expect(await outcome(importer)).toBe("routes");
    expect(importer).toHaveBeenCalledTimes(1);
    expect(server).not.toHaveBeenCalled();
  });

  it("imports again after a brief failure, for a browser that asks again", async () => {
    server.mockImplementation(offline);
    const importer = vi.fn(async () => "routes").mockRejectedValueOnce(dropped()).mockRejectedValueOnce(dropped());
    expect(await outcome(importer)).toBe("routes");
    expect(importer).toHaveBeenCalledTimes(3);
  });

  it("gives up for a reload once the server answers, for a browser that remembers the failure", async () => {
    server.mockImplementationOnce(offline);
    const importer = vi.fn(() => Promise.reject(dropped()));
    const error = await outcome(importer);
    expect(isChunkLoadError(error)).toBe(true);
    expect(importer).toHaveBeenCalledTimes(3);
    expect(server).toHaveBeenCalledTimes(2);
  });

  it("does not ask for a reload while the server cannot be reached", async () => {
    server.mockImplementation(offline);
    const error = await outcome(() => Promise.reject(dropped()));
    expect(error).toBeInstanceOf(StaleBuildError);
    expect(isChunkFailure(error)).toBe(true);
  });

  it("does not come up without its stylesheet", async () => {
    // Vite's second import of a chunk leaves out a stylesheet that failed.
    const importer = vi.fn(async () => "unstyled").mockRejectedValueOnce(new Error("Unable to preload CSS for /assets/routes-B1.css") as never);
    expect(isChunkLoadError(await outcome(importer))).toBe(true);
    expect(importer).toHaveBeenCalledTimes(1);
  });

  it("passes on an error of the module's own at once", async () => {
    const own = new TypeError("Cannot read properties of undefined");
    const importer = vi.fn(() => Promise.reject(own));
    expect(await outcome(importer)).toBe(own);
    expect(importer).toHaveBeenCalledTimes(1);
  });
});

describe("a chunk that did not load", () => {
  /** What takes the app's place, as App.tsx renders it. */
  function shown(error: Error) {
    const Screen = staleChunkModule(error, "default").default;
    let thrown: unknown;
    try {
      render(<Screen />);
    } catch (e) {
      thrown = e;
    }
    return thrown;
  }

  it("reloads the page once a session, then says so", () => {
    expect(shown(dropped())).toBeUndefined();
    expect(reload).toHaveBeenCalledTimes(1);
    const error = shown(dropped());
    expect(error).toBeInstanceOf(StaleBuildError);
    expect(reload).toHaveBeenCalledTimes(1);

    render(<RouteErrorFallback error={error} />);
    expect(screen.getByRole("heading", { name: "This screen could not load" })).toBeInTheDocument();
    expect(screen.getByText(/Check your connection, then reload/)).toBeInTheDocument();
    screen.getByRole("button", { name: "Reload" }).click();
    expect(reload).toHaveBeenCalledTimes(2);
  });

  it("keeps its one reload while the server cannot be reached", () => {
    expect(shown(new StaleBuildError(dropped()))).toBeInstanceOf(StaleBuildError);
    expect(reload).not.toHaveBeenCalled();
    expect(shown(dropped())).toBeUndefined();
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("knows Safari's words for a chunk answered with the app's page", () => {
    expect(isChunkLoadError(new TypeError(`'text/html' is not a valid JavaScript MIME type for module script '${URL_}'.`))).toBe(true);
  });

  it.each(["starting", "live", "reconnecting"] as const)("waits for the end of a call that is %s", (phase) => {
    useVoiceCallStore.setState({ phase });
    expect(shown(dropped())).toBeUndefined();
    expect(screen.getByRole("status")).toHaveTextContent("It reloads after the call.");
    act(() => useVoiceCallStore.setState({ phase: "ended", saving: true }));
    expect(reload).not.toHaveBeenCalled();
    act(() => useVoiceCallStore.setState({ saving: false }));
    expect(reload).toHaveBeenCalledTimes(1);
  });
});
