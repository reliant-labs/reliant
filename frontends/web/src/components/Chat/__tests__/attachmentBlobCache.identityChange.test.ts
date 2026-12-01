import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetAccountScopedStateSync } from "../../../lib/auth/accountScopedState";
import {
  beginSessionTransition,
  resetSessionOwnerForTests,
  setSessionOwner,
} from "../../../lib/auth/sessionOwner";
import {
  peekAttachmentBlob,
  resetAttachmentBlobCache,
  retainAttachmentBlob,
} from "../attachmentBlobCache";
import { cachedImageSize, resetImageSizeCache } from "../imageSizeCache";

const fetchBlob = vi.hoisted(() => vi.fn<() => Promise<Blob>>());
vi.mock("../../../hooks/attachment-queries", () => ({
  fetchAttachmentBlob: fetchBlob,
}));

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

// The synchronous identity-change sequence used by authStore. Replacing an
// API key also transitions, even though both keys have the same synthetic user.
function replaceIdentity(next: string | null) {
  beginSessionTransition();
  resetAccountScopedStateSync();
  setSessionOwner(next);
}

beforeEach(() => {
  resetSessionOwnerForTests();
  setSessionOwner("account-a");
  fetchBlob.mockReset().mockResolvedValue(new Blob(["private pixels"]));
  let seq = 0;
  vi.stubGlobal("URL", {
    createObjectURL: vi.fn(() => `blob:test/${++seq}`),
    revokeObjectURL: vi.fn(),
  });
  vi.stubGlobal("Image", class {});
});

afterEach(() => {
  resetAttachmentBlobCache();
  resetImageSizeCache();
  resetSessionOwnerForTests();
  vi.unstubAllGlobals();
});

for (const [transition, next] of [
  ["sign-out", null],
  ["account replacement", "account-b"],
  ["API-key replacement", "account-a"],
] as const) {
  describe(transition, () => {
    it("synchronously revokes cached bytes, including pinned images", async () => {
      const old = await retainAttachmentBlob("attachment");
      replaceIdentity(next);
      expect(URL.revokeObjectURL).toHaveBeenCalledWith(old.url);
      expect(peekAttachmentBlob("attachment")).toBeUndefined();
      if (next === null) {
        await expect(retainAttachmentBlob("attachment")).rejects.toThrow("session");
        expect(fetchBlob).toHaveBeenCalledTimes(1);
      } else {
        const fresh = await retainAttachmentBlob("attachment");
        expect(fresh.url).not.toBe(old.url);
        expect(fetchBlob).toHaveBeenCalledTimes(2);
      }
    });

    it("rejects a fetch that completes after the transition without publishing bytes", async () => {
      const fetch = deferred<Blob>();
      fetchBlob.mockReturnValueOnce(fetch.promise);
      const old = expect(retainAttachmentBlob("attachment")).rejects.toThrow("session");
      replaceIdentity(next);
      fetch.resolve(new Blob(["old pixels"]));
      await old;
      expect(peekAttachmentBlob("attachment")).toBeUndefined();
      expect(URL.createObjectURL).not.toHaveBeenCalled();
      if (next !== null) {
        await retainAttachmentBlob("attachment");
        expect(fetchBlob).toHaveBeenCalledTimes(2);
      }
    });

    it("revokes a pending decode immediately and cannot publish its URL or size", async () => {
      const decode = deferred<void>();
      const started = deferred<void>();
      vi.stubGlobal("Image", class {
        src = "";
        naturalWidth = 100;
        naturalHeight = 50;
        decode() {
          started.resolve();
          return decode.promise;
        }
      });
      const old = expect(retainAttachmentBlob("attachment")).rejects.toThrow("session");
      await started.promise;
      replaceIdentity(next);
      expect(URL.revokeObjectURL).toHaveBeenCalledWith("blob:test/1");
      // New work with the same attachment ID must not join the old promise.
      vi.stubGlobal("Image", class {});
      const fresh = next === null ? undefined : await retainAttachmentBlob("attachment");
      decode.resolve();
      await old;
      expect(cachedImageSize("attachment")).toBeUndefined();
      expect(peekAttachmentBlob("attachment")).toBe(fresh);
      if (fresh) expect(URL.revokeObjectURL).not.toHaveBeenCalledWith(fresh.url);
    });
  });
}
