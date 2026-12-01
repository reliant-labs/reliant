/**
 * Load image attachments as blob URLs.
 *
 * Extracted from MessageAttachments so the transcript's two image surfaces —
 * the small uploaded-file chips and the large inline generated images — share
 * ONE loading path. There is no HTTP route that serves attachment bytes
 * (`attachment.url` is vestigial), so the only way to get pixels is
 * `fetchAttachmentBlob` (GetAttachment), and a second copy of this effect would
 * be a second place for the revoke/cancel bookkeeping to drift.
 *
 * The bytes live in the page-wide attachmentBlobCache, not in this hook's
 * state: a transcript row remounts every time it scrolls back into the
 * virtualizer's window, and a remount must render the image it already had on
 * its first frame — not a placeholder that changes the row's height under the
 * reader (see attachmentBlobCache.ts).
 */

import { useEffect, useRef, useState } from "react";
import { currentSessionOwner, isCurrentSessionOwner } from "../../lib/auth/sessionOwner";
import {
  peekAttachmentBlob,
  releaseAttachmentBlob,
  retainAttachmentBlob,
  type CachedAttachmentBlob,
} from "./attachmentBlobCache";

/** Attachment fields this hook needs — narrower than the full Attachment. */
interface LoadableAttachment {
  id: string;
  mimeType?: string;
}

export interface AttachmentBlobUrls {
  /** attachment id -> blob URL, present once the bytes have arrived. */
  blobUrls: Map<string, string>;
  /** The same bytes backing each URL, for actions that require a Blob immediately. */
  blobs: Map<string, Blob>;
  /** attachment ids whose fetch failed. */
  failedIds: Set<string>;
}

export function isImageMimeType(mimeType: string | undefined): boolean {
  return Boolean(mimeType?.startsWith("image/"));
}

interface Loaded {
  blobUrls: Map<string, string>;
  blobs: Map<string, Blob>;
}

function withEntries(prev: Loaded, loaded: ReadonlyArray<[string, CachedAttachmentBlob]>): Loaded {
  const fresh = loaded.filter(([id, entry]) => prev.blobUrls.get(id) !== entry.url);
  if (fresh.length === 0) return prev;
  const blobUrls = new Map(prev.blobUrls);
  const blobs = new Map(prev.blobs);
  for (const [id, entry] of fresh) {
    blobUrls.set(id, entry.url);
    blobs.set(id, entry.blob);
  }
  return { blobUrls, blobs };
}

export function useAttachmentBlobUrls(
  attachments: readonly LoadableAttachment[] | undefined,
): AttachmentBlobUrls {
  // Both callers build their array during render — `.filter()` in
  // MessageGeneratedImages, `.flatMap()` inside a `segments.map()` callback in
  // ChatMessage — so the reference changes every render and neither can hoist
  // it into a useMemo (the ChatMessage one sits in a loop body, where hooks are
  // illegal). Keying the effect on the array identity therefore re-ran it on
  // every render; the ids are what the effect actually depends on.
  const imageIdsKey = (attachments || [])
    .filter((attachment) => isImageMimeType(attachment.mimeType))
    .map((attachment) => attachment.id)
    .join(",");

  // Seeded from the cache, so a remounted row paints its image at once.
  const [loaded, setLoaded] = useState<Loaded>(() => {
    const cached = imageIdsKey
      .split(",")
      .flatMap((id): [string, CachedAttachmentBlob][] => {
        const entry = id ? peekAttachmentBlob(id) : undefined;
        return entry ? [[id, entry]] : [];
      });
    return withEntries({ blobUrls: new Map(), blobs: new Map() }, cached);
  });
  const [failedIds, setFailedIds] = useState<Set<string>>(new Set());
  const loadedRef = useRef(loaded);
  loadedRef.current = loaded;

  useEffect(() => {
    const ids = imageIdsKey ? imageIdsKey.split(",") : [];
    if (ids.length === 0) return;
    let cancelled = false;
    const owner = currentSessionOwner();
    // Every id this run holds in the cache; released when the ids change or
    // the component unmounts, never while the <img> still shows the URL.
    const retained: string[] = [];

    const load = async () => {
      const results = await Promise.allSettled(
        ids.map(async (id): Promise<[string, CachedAttachmentBlob]> => {
          const entry = await retainAttachmentBlob(id);
          if (cancelled) {
            releaseAttachmentBlob(id, owner);
          } else {
            retained.push(id);
          }
          return [id, entry];
        }),
      );
      if (cancelled || !isCurrentSessionOwner(owner)) return;

      const ok: [string, CachedAttachmentBlob][] = [];
      const failed: string[] = [];
      results.forEach((result, index) => {
        if (result.status === "fulfilled") {
          ok.push(result.value);
        } else {
          console.error("Error loading image:", { id: ids[index], error: result.reason });
          failed.push(ids[index]);
        }
      });
      // Skip the re-render when the seeded state already had every URL.
      if (withEntries(loadedRef.current, ok) !== loadedRef.current) {
        setLoaded((prev) => withEntries(prev, ok));
      }
      if (failed.length > 0) {
        setFailedIds((prev) => new Set([...prev, ...failed]));
      }
    };

    void load();

    return () => {
      cancelled = true;
      retained.forEach((id) => releaseAttachmentBlob(id, owner));
    };
  }, [imageIdsKey]);

  return { blobUrls: loaded.blobUrls, blobs: loaded.blobs, failedIds };
}
