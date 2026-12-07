import type { components } from "./openapi.gen";

export type SortOrder = components["parameters"]["SortQuery"];

export type ApiSuccessType<T extends Record<string, unknown>> = {
  error: false;
  message?: string;
  data: T;
};

export type ApiFailureType = {
  error: true;
  message: string;
  // Stamped by the client, also on synthesized failures; not in the JSON.
  status?: number;
  // A 429's Retry-After, stamped like `status`.
  retryAfterSec?: number;
  data?: never;
};

export type ApiResponseType<T extends Record<string, unknown>> =
  | ApiSuccessType<T>
  | ApiFailureType;
