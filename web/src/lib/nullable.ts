/**
 * Nullable helpers: unwrap backend nullable types (Valid + value) into plain values.
 * Works with nullable database wrapper types from the Go backend.
 * — same shape from the backend. Also accepts already-plain values for API responses that send strings/numbers.
 */

import type { components } from "@/types/openapi.gen";
import type { NullableInt64, NullableString } from "@/types/nullable";

type NullableFloat64 = components["schemas"]["SqlNullFloat64"];

/**
 * Returns a string or null. Accepts nullable object (Valid + String) or plain string.
 * Use for poster_path, backdrop_path, and any DB/API string that may be nullable.
 *
 * @example
 * import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
 * const url = buildTmdbImageUrl(unwrapString(movie.poster_path), TMDB_POSTER_SIZE);
 */
export function unwrapString(
  value: NullableString | string | null | undefined,
): string | null {
  if (value == null) return null;
  if (typeof value === "string") return value;
  return value.Valid ? value.String : null;
}

/**
 * Same as unwrapString but returns undefined when not valid.
 * Useful for optional props that expect string | undefined.
 */
export function unwrapStringOrUndefined(
  value: NullableString | string | null | undefined,
): string | undefined {
  if (value == null) return undefined;
  if (typeof value === "string") return value;
  return value.Valid ? value.String : undefined;
}

/**
 * The string trimmed and lower-cased for matching against a known list
 * (pixel formats, codec profiles, color transfers), or undefined when missing.
 */
export function unwrapNormalizedString(
  value: NullableString | string | null | undefined,
): string | undefined {
  return unwrapStringOrUndefined(value)?.trim().toLowerCase();
}

/**
 * Returns a number or null. Accepts nullable object (Valid + Int64) or plain number.
 *
 * @example
 * const year = unwrapInt(movie.year);
 */
export function unwrapInt(
  value: NullableInt64 | number | null | undefined,
): number | null {
  if (value == null) return null;
  if (typeof value === "number") return value;
  return value.Valid ? value.Int64 : null;
}

/**
 * Returns a number or null. Accepts nullable object (Valid + Float64) or plain number.
 *
 * @example
 * const durationSec = unwrapFloat(movie.duration);
 */
export function unwrapFloat(
  value: NullableFloat64 | number | null | undefined,
): number | null {
  if (value == null) return null;
  if (typeof value === "number") return value;
  return value.Valid ? value.Float64 : null;
}

/**
 * Same as unwrapFloat but returns undefined when not valid.
 */
export function unwrapFloatOrUndefined(
  value: NullableFloat64 | number | null | undefined,
): number | undefined {
  if (value == null) return undefined;
  if (typeof value === "number") return value;
  return value.Valid ? value.Float64 : undefined;
}

/**
 * Trims a free-text catalog field and returns null when nothing is left, so a
 * blank certification, status, or language never renders an empty row.
 */
export function trimmedOrNull(value: string | null | undefined): string | null {
  if (value == null) return null;
  const trimmed = value.trim();
  return trimmed === "" ? null : trimmed;
}
