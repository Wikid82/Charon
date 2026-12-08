/**
 * PNG fixtures for the proxy host icon crop step (PR #2220 and the crop/pan design).
 *
 * The crop step turns any picked or linked image into a square PNG, so the E2E specs need images whose
 * shape is not square. These constants are generated once and checked in, so the specs stay deterministic.
 */

/** A 64×32 PNG: the left half is red, the right half is blue. Not square, so a stored square proves the crop. */
export const NON_SQUARE_PNG_BASE64 =
  "iVBORw0KGgoAAAANSUhEUgAAAEAAAAAgCAIAAAAt/+nTAAAAOElEQVR4nO3PsQkAAAzDsPz/dHpFliLwbFCaTBvvu94DAAAAAAAAAAAAAAAAAAAAAAAAAAAAPAQcOkv4asq/aw0AAAAASUVORK5CYII";

/** A 2049×1 PNG. One pixel high, so it stays tiny while exceeding the 2048 px per-side limit. */
export const OVERSIZED_PNG_BASE64 =
  "iVBORw0KGgoAAAANSUhEUgAACAEAAAABCAIAAAAqtLKbAAAAHklEQVR4nO3CAQ0AAAzDoEq/9PtYINSlqqqqqqrufen0AL1CmjZ6AAAAAElFTkSuQmCC";

export const NON_SQUARE_PNG = Buffer.from(NON_SQUARE_PNG_BASE64, "base64");
export const OVERSIZED_PNG = Buffer.from(OVERSIZED_PNG_BASE64, "base64");

/** The non-square fixture as the `data:` URL the link-preview endpoint returns. */
export const NON_SQUARE_PNG_DATA_URL = `data:image/png;base64,${NON_SQUARE_PNG_BASE64}`;

/**
 * Reads the width and height from a PNG's IHDR chunk. Bytes 16-19 hold the width and 20-23 the height,
 * both big-endian. Used to check that a stored icon is square.
 */
export function pngSize(buf: Buffer): { width: number; height: number } {
  return { width: buf.readUInt32BE(16), height: buf.readUInt32BE(20) };
}
