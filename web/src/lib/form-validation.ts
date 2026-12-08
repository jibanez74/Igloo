import {
  PLAYLIST_DESCRIPTION_MAX_LENGTH,
  PLAYLIST_NAME_MAX_LENGTH,
  USER_PASSWORD_MAX_BYTES,
  USER_PASSWORD_MIN_LENGTH,
} from "@/lib/constants";
import { codePointLength } from "@/lib/utils";

/** Deliberately loose: the server does the rest. */
export function isValidEmail(email: string) {
  return /^[^\s@]+@[^\s@]+$/.test(email);
}

export const PASSWORD_HINT = `At least ${USER_PASSWORD_MIN_LENGTH} characters.`;

/**
 * Mirrors the server: a minimum in code points, a maximum in UTF-8 bytes,
 * worded in characters.
 */
export function passwordRuleError(
  password: string,
  label = "Password",
): string | null {
  if (codePointLength(password) < USER_PASSWORD_MIN_LENGTH) {
    return `${label} must be at least ${USER_PASSWORD_MIN_LENGTH} characters.`;
  }
  if (new TextEncoder().encode(password).length > USER_PASSWORD_MAX_BYTES) {
    return `${label} is too long. The limit is ${USER_PASSWORD_MAX_BYTES} characters, fewer with accents or emoji.`;
  }
  return null;
}

export function playlistFieldsError(
  name: string,
  description: string,
): string | null {
  const trimmedName = name.trim();
  if (!trimmedName) return "Playlist name is required";
  if (codePointLength(trimmedName) > PLAYLIST_NAME_MAX_LENGTH) {
    return `Playlist name is too long (max ${PLAYLIST_NAME_MAX_LENGTH} characters)`;
  }
  if (codePointLength(description.trim()) > PLAYLIST_DESCRIPTION_MAX_LENGTH) {
    return `Playlist description is too long (max ${PLAYLIST_DESCRIPTION_MAX_LENGTH} characters)`;
  }
  return null;
}
