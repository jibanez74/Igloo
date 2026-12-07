import type {
  NullableFloat64,
  NullableInt64,
  NullableString,
} from "@/types/nullable";

export function unwrapString(
  value: NullableString | string | null | undefined,
): string | null {
  if (value == null) return null;
  if (typeof value === "string") return value;
  return value.Valid ? value.String : null;
}

export function unwrapStringOrUndefined(
  value: NullableString | string | null | undefined,
): string | undefined {
  if (value == null) return undefined;
  if (typeof value === "string") return value;
  return value.Valid ? value.String : undefined;
}

export function unwrapNormalizedString(
  value: NullableString | string | null | undefined,
): string | undefined {
  return unwrapStringOrUndefined(value)?.trim().toLowerCase();
}

export function unwrapInt(
  value: NullableInt64 | number | null | undefined,
): number | null {
  if (value == null) return null;
  if (typeof value === "number") return value;
  return value.Valid ? value.Int64 : null;
}

export function unwrapFloat(
  value: NullableFloat64 | number | null | undefined,
): number | null {
  if (value == null) return null;
  if (typeof value === "number") return value;
  return value.Valid ? value.Float64 : null;
}

export function unwrapFloatOrUndefined(
  value: NullableFloat64 | number | null | undefined,
): number | undefined {
  if (value == null) return undefined;
  if (typeof value === "number") return value;
  return value.Valid ? value.Float64 : undefined;
}

export function trimmedOrNull(value: string | null | undefined): string | null {
  if (value == null) return null;
  const trimmed = value.trim();
  return trimmed === "" ? null : trimmed;
}
