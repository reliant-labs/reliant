/**
 * One page-wide cache of attachment image bytes, as blob URLs. Each image is
 * decoded once on load so its natural size is in imageSizeCache before the
 * first <img> renders.
 *
 * Why it exists: the transcript is virtualized, so a row scrolled out of the
 * overscan window UNMOUNTS and remounts when it scrolls back. With the bytes
 * held in component state, every remount started empty: it fetched the image
 * again (GetAttachment is uncached), rendered the loading placeholder, then an
 * <img> with no size until it decoded, then the real image. The row's height
 * went cached → placeholder → ~0 → natural while the reader was scrolling
 * across it, and the virtualizer corrected scrollTop for each change — the
 * jag. Attachment bytes never change for an id, so the URL (and, in
 * imageSizeCache, the decoded size) can outlive the component: a remount
 * renders the finished image at its final size on its first frame.
 *
 * Ownership: an entry is pinned while any mounted component holds it
 * (`retain`/`release`). Released entries stay cached for the next remount,
 * up to IDLE_CAPACITY of them; past that the least recently released is
 * revoked. A held URL is revoked only on an account transition, which also
 * invalidates all pending work from the previous session.
 */

import { fetchAttachmentBlob } from "../../hooks/attachment-queries";
import { onAccountChange } from "../../lib/auth/accountScopedState";
import { currentSessionOwner, isCurrentSessionOwner, type SessionOwner } from "../../lib/auth/sessionOwner";
import { rememberImageSize } from "./imageSizeCache";

export interface CachedAttachmentBlob {
  url: string;
  blob: Blob;
}

interface Entry extends CachedAttachmentBlob {
  holders: number;
  /** Monotonic release order: the lowest idle one is evicted first. */
  releasedAt: number;
}

/**
 * Released images kept for a remount. A screenful of scroll-back is a handful
 * of image rows; this covers many screens of them without holding a long
 * chat's every image in memory.
 */
const IDLE_CAPACITY = 64;

const entries = new Map<string, Entry>();
const inflight = new Map<string, Promise<Entry>>();
let releaseSeq = 0;
let generation = 0;
const decodingUrls = new Set<string>();

function cacheKey(owner: SessionOwner, id: string): string {
  return JSON.stringify([owner.userId, owner.epoch, id]);
}

onAccountChange(resetAttachmentBlobCache);

/** The cached bytes for an id, if loaded. Does not retain. */
export function peekAttachmentBlob(id: string): CachedAttachmentBlob | undefined {
  const owner = currentSessionOwner();
  return isCurrentSessionOwner(owner) ? entries.get(cacheKey(owner, id)) : undefined;
}

/**
 * Load an attachment's bytes (or reuse them) and pin the entry until
 * `releaseAttachmentBlob`. Concurrent loads of one id share one fetch.
 */
export async function retainAttachmentBlob(id: string): Promise<CachedAttachmentBlob> {
  const owner = currentSessionOwner();
  const capturedGeneration = generation;
  const assertCurrent = () => {
    if (!isCurrentSessionOwner(owner) || capturedGeneration !== generation) {
      throw new Error("The attachment's session is no longer current");
    }
  };
  assertCurrent();
  const key = cacheKey(owner, id);
  const cached = entries.get(key);
  if (cached) {
    cached.holders += 1;
    return cached;
  }
  let pending = inflight.get(key);
  if (!pending) {
    pending = (async () => {
      let url: string | undefined;
      try {
        const blob = await fetchAttachmentBlob(id);
        assertCurrent();
        url = URL.createObjectURL(blob);
        decodingUrls.add(url);
        // Decode before publication, but never publish an old session's size
        // or bytes if the identity changes while decoding.
        await decodeSize(id, url, assertCurrent);
        assertCurrent();
        decodingUrls.delete(url);
        const entry: Entry = { url, blob, holders: 0, releasedAt: 0 };
        entries.set(key, entry);
        return entry;
      } catch (error) {
        if (url && decodingUrls.delete(url)) URL.revokeObjectURL(url);
        throw error;
      } finally {
        if (capturedGeneration === generation) inflight.delete(key);
      }
    })();
    inflight.set(key, pending);
  }
  const entry = await pending;
  assertCurrent();
  entry.holders += 1;
  return entry;
}

/** Unpin an entry retained by `retainAttachmentBlob`; it stays cached while room allows. */
export function releaseAttachmentBlob(id: string, owner = currentSessionOwner()): void {
  const entry = entries.get(cacheKey(owner, id));
  if (!entry || entry.holders === 0) return;
  entry.holders -= 1;
  if (entry.holders === 0) {
    entry.releasedAt = ++releaseSeq;
    evictIdle();
  }
}

function evictIdle(): void {
  const idle = [...entries].filter(([, entry]) => entry.holders === 0);
  if (idle.length <= IDLE_CAPACITY) return;
  idle.sort(([, a], [, b]) => a.releasedAt - b.releasedAt);
  for (const [id, entry] of idle.slice(0, idle.length - IDLE_CAPACITY)) {
    entries.delete(id);
    URL.revokeObjectURL(entry.url);
  }
}

async function decodeSize(key: string, url: string, assertCurrent: () => void): Promise<void> {
  if (typeof Image === "undefined") return;
  const image = new Image();
  if (typeof image.decode !== "function") return;
  image.src = url;
  try {
    await image.decode();
    assertCurrent();
    rememberImageSize(key, image);
  } catch {
    // Not decodable here (an unsupported format, say): the <img> reports
    // its own load or error, and its size is remembered on load.
  }
}

/** Synchronously discard private bytes, including held and decoding URLs, on account changes. */
export function resetAttachmentBlobCache(): void {
  generation += 1;
  for (const url of decodingUrls) URL.revokeObjectURL(url);
  decodingUrls.clear();
  for (const entry of entries.values()) URL.revokeObjectURL(entry.url);
  entries.clear();
  inflight.clear();
  releaseSeq = 0;
}
