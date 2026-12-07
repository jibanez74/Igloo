import type { ApiFailureType, ApiResponseType } from "@/types/api";

/** For the infinite track lists, whose pages cannot hold a failure envelope. */
export class ApiFailureError extends Error {
  readonly failure: ApiFailureType;

  constructor(failure: ApiFailureType) {
    super(failure.message);
    this.name = "ApiFailureError";
    this.failure = failure;
  }
}

export function unwrapApiData<T extends Record<string, unknown>>(
  res: ApiResponseType<T>,
): T {
  if (res.error) throw new ApiFailureError(res);
  return res.data;
}

export function isApiFailure(data: unknown): data is ApiFailureType {
  return (
    typeof data === "object" &&
    data !== null &&
    "error" in data &&
    data.error === true &&
    "message" in data &&
    typeof data.message === "string"
  );
}

export function tooManyAttemptsMessage(retryAfterSec?: number): string {
  if (!retryAfterSec || retryAfterSec <= 0) return "Too many attempts.";
  if (retryAfterSec < 60) {
    return `Too many attempts. Wait ${retryAfterSec} ${retryAfterSec === 1 ? "second" : "seconds"}.`;
  }
  const minutes = Math.ceil(retryAfterSec / 60);
  return `Too many attempts. Wait ${minutes} ${minutes === 1 ? "minute" : "minutes"}.`;
}

/**
 * The server's message only for a 4xx other than 404/429: a 404 body is
 * canned and a 5xx message is internal text, not copy for a person.
 */
export function apiErrorMessage(error: unknown, fallback: string): string {
  const data = error instanceof ApiFailureError ? error.failure : error;
  if (!isApiFailure(data)) return fallback;
  const { status } = data;
  if (status === 429) return tooManyAttemptsMessage(data.retryAfterSec);
  if (typeof status === "number" && (status === 404 || status >= 500)) {
    return fallback;
  }
  return data.message || fallback;
}
