// Copyright (c) 2025 Reliant Labs
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const env = vi.hoisted(() => ({ electron: false, forge: false }));
const saveBlob = vi.hoisted(() => vi.fn());
const toastError = vi.hoisted(() => vi.fn());
vi.mock("../../../lib/constants", async (original) => ({ ...(await original<object>()), isElectron: () => env.electron }));
vi.mock("../../../lib/auth/forge-api", async (original) => ({ ...(await original<object>()), isForgeAuth: () => env.forge }));
vi.mock("../../../lib/connect", () => ({ reliantApiBaseUrl: () => "https://api.test" }));
vi.mock("../../../api/authProvider", () => ({ getAuthTokenProvider: () => ({ getToken: async () => null }) }));
vi.mock("../../../lib/saveBlob", () => ({ saveBlob }));
vi.mock("sonner", () => ({ toast: { error: toastError } }));

import { MessageGeneratedVideos } from "../MessageGeneratedVideos";
import type { Attachment } from "../../../types/chat";

const url = "https://api.test/api/attachments/a1/content";
const clickDownload = async () => {
  render(<MessageGeneratedVideos attachments={[{ id: "a1", filename: "clip.mp4", mimeType: "video/mp4" } as Attachment]} />);
  const link = await screen.findByRole("link", { name: "Download clip.mp4" });
  expect(link).toHaveAttribute("href", url);
  return fireEvent.click(link); // false when the link's own download was prevented
};

describe("downloading a generated video", () => {
  const fetchMock = vi.fn();
  beforeEach(() => {
    Object.assign(env, { electron: false, forge: false });
    vi.clearAllMocks();
    vi.stubGlobal("fetch", fetchMock);
  });
  afterEach(() => vi.unstubAllGlobals());

  it.each([
    { electron: false, forge: true },
    { electron: true, forge: false },
  ])("leaves the link to the browser ($electron, $forge)", async (on) => {
    Object.assign(env, on);
    expect(await clickDownload()).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("reads and saves it on the desktop with forge sign-in", async () => {
    Object.assign(env, { electron: true, forge: true });
    const blob = new Blob(["v"]);
    fetchMock.mockResolvedValue({ ok: true, blob: async () => blob });
    expect(await clickDownload()).toBe(false);
    await waitFor(() => expect(saveBlob).toHaveBeenCalledWith(blob, "clip.mp4"));
    expect(fetchMock).toHaveBeenCalledWith(url);
  });

  it("says so when it cannot", async () => {
    Object.assign(env, { electron: true, forge: true });
    fetchMock.mockResolvedValue({ ok: false, status: 404 });
    await clickDownload();
    await waitFor(() => expect(toastError).toHaveBeenCalledWith("Couldn't download clip.mp4", { description: "HTTP 404" }));
    expect(saveBlob).not.toHaveBeenCalled();
  });
});
