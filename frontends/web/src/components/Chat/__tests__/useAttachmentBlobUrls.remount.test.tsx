/**
 * A transcript row is virtualized: it unmounts when it scrolls out of the
 * overscan window and remounts when it scrolls back. The image it showed must
 * be there on the remount's FIRST render — no refetch, no placeholder — or the
 * row's height changes under a reader mid-scroll and the transcript jags.
 *
 * Also pinned: an image released by every holder stays cached (that is the
 * point), but the cache is bounded, and a URL is never revoked while a mounted
 * component still holds it.
 */

import { renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import {
  peekAttachmentBlob,
  releaseAttachmentBlob,
  resetAttachmentBlobCache,
  retainAttachmentBlob,
} from "../attachmentBlobCache";
import { useAttachmentBlobUrls } from "../useAttachmentBlobUrls";
import { setSessionOwner } from "../../../lib/auth/sessionOwner";

const fetchAttachmentBlob = vi.fn(async (id: string) => new Blob([id], { type: "image/png" }));
vi.mock("../../../hooks/attachment-queries", () => ({
  fetchAttachmentBlob: (id: string) => fetchAttachmentBlob(id),
}));

let objectUrlSeq = 0;
beforeAll(() => {
  setSessionOwner("image-test-user");
  URL.createObjectURL = vi.fn(() => `blob:mock/${++objectUrlSeq}`);
  URL.revokeObjectURL = vi.fn();
});

const image = (id: string) => [{ id, mimeType: "image/png" }];

describe("useAttachmentBlobUrls across remounts", () => {
  beforeEach(() => {
    fetchAttachmentBlob.mockClear();
    (URL.revokeObjectURL as ReturnType<typeof vi.fn>).mockClear();
  });
  afterEach(() => resetAttachmentBlobCache());

  it("renders a remounted image on its first render, without refetching", async () => {
    const first = renderHook(() => useAttachmentBlobUrls(image("att-1")));
    await waitFor(() => expect(first.result.current.blobUrls.size).toBe(1));
    const url = first.result.current.blobUrls.get("att-1");
    first.unmount();

    const second = renderHook(() => useAttachmentBlobUrls(image("att-1")));
    // Synchronously after mount, before any effect's fetch could resolve.
    expect(second.result.current.blobUrls.get("att-1")).toBe(url);
    await waitFor(() => expect(second.result.current.blobUrls.get("att-1")).toBe(url));

    expect(fetchAttachmentBlob).toHaveBeenCalledTimes(1);
    expect(URL.revokeObjectURL).not.toHaveBeenCalledWith(url);
  });

  it("shares one fetch between two components showing the same image", async () => {
    const a = renderHook(() => useAttachmentBlobUrls(image("att-shared")));
    const b = renderHook(() => useAttachmentBlobUrls(image("att-shared")));
    await waitFor(() => expect(a.result.current.blobUrls.size).toBe(1));
    await waitFor(() => expect(b.result.current.blobUrls.size).toBe(1));

    expect(fetchAttachmentBlob).toHaveBeenCalledTimes(1);
    expect(a.result.current.blobUrls.get("att-shared")).toBe(b.result.current.blobUrls.get("att-shared"));
  });

  it("evicts the oldest released images past its bound, never a held one", async () => {
    const held = await retainAttachmentBlob("att-held");

    const released: string[] = [];
    for (let i = 0; i < 80; i++) {
      released.push((await retainAttachmentBlob(`att-${i}`)).url);
      releaseAttachmentBlob(`att-${i}`);
    }

    const revoke = URL.revokeObjectURL as ReturnType<typeof vi.fn>;
    // The first ones released went; the most recent are kept for a remount.
    expect(revoke).toHaveBeenCalledWith(released[0]);
    expect(revoke).not.toHaveBeenCalledWith(released[released.length - 1]);
    expect(revoke).not.toHaveBeenCalledWith(held.url);
    expect(peekAttachmentBlob("att-0")).toBeUndefined();
    expect(peekAttachmentBlob("att-79")?.url).toBe(released[79]);
  });
});
