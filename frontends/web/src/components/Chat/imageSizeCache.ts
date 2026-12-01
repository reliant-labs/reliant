/**
 * The natural size each transcript image decoded to, by attachment id or src.
 *
 * A virtualized transcript row unmounts when it leaves the overscan window and
 * remounts when it scrolls back. An <img> knows its size only once it has
 * decoded, so a remounted image row was 0px tall for a frame or more and then
 * grew — the virtualizer corrected scrollTop for each change, and the reader
 * saw the transcript jag. Given the remembered size as width/height attributes,
 * the remounted <img> is its final height before it decodes.
 */

export interface ImageSize {
  width: number;
  height: number;
}

/** A few bytes each; bounded only so a very long session cannot grow it without end. */
const CAPACITY = 2048;

const sizes = new Map<string, ImageSize>();

/** The size an image decoded to last time, so a remount can reserve its box. */
export function cachedImageSize(key: string): ImageSize | undefined {
  return sizes.get(key);
}

/** Record an image's decoded size under its attachment id or src. */
export function rememberImageSize(key: string, image: HTMLImageElement): void {
  const { naturalWidth: width, naturalHeight: height } = image;
  if (!width || !height || sizes.has(key)) return;
  if (sizes.size >= CAPACITY) {
    const oldest = sizes.keys().next().value;
    if (oldest !== undefined) sizes.delete(oldest);
  }
  sizes.set(key, { width, height });
}

/** Tests only: forget every size. */
export function resetImageSizeCache(): void {
  sizes.clear();
}
