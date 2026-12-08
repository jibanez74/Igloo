import { ISO_639_2_TO_1, LANGUAGE_NAMES } from "@/lib/constants";
import type { LibraryMovieCrewType } from "@/types/movies";

const months = [
  "January",
  "February",
  "March",
  "April",
  "May",
  "June",
  "July",
  "August",
  "September",
  "October",
  "November",
  "December",
];

const usdCurrencyFormatter = new Intl.NumberFormat("en-US", {
  style: "currency",
  currency: "USD",
  maximumFractionDigits: 0,
});

// Spotify cuts release dates to the month or year ("1999", "1999-05").
const DATE_ONLY_PATTERN = /^(\d{4})(?:-(\d{2})(?:-(\d{2}))?)?$/;

// `new Date("2024-03-01")` is UTC midnight, a day early west of UTC, so a
// date-only string is built as a local date. Never `new Date(stored)`.
export function parseCatalogDate(date: string) {
  const dateOnly = DATE_ONLY_PATTERN.exec(date);
  if (!dateOnly) return new Date(date);

  // setFullYear, not the Date constructor, which reads years 0-99 as 1900-1999.
  const local = new Date(0);
  local.setFullYear(
    Number(dateOnly[1]),
    Number(dateOnly[2] ?? 1) - 1,
    Number(dateOnly[3] ?? 1),
  );
  local.setHours(0, 0, 0, 0);

  return local;
}

const SQLITE_TIMESTAMP_PATTERN = /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/;

// SQLite CURRENT_TIMESTAMP is UTC without a zone, which `new Date` reads as
// local time.
export function parseServerTimestamp(timestamp: string) {
  return new Date(
    SQLITE_TIMESTAMP_PATTERN.test(timestamp)
      ? `${timestamp.replace(" ", "T")}Z`
      : timestamp,
  );
}

// Spotify reports an unknown release date as "0000", so year 0 is null.
export function catalogYear(date: string | null | undefined): number | null {
  if (!date) return null;

  const year = parseCatalogDate(date).getFullYear();

  return Number.isNaN(year) || year < 1 ? null : year;
}

export function formatDate(date: string) {
  const d = parseCatalogDate(date);

  return `${months[d.getMonth()]} ${d.getDate()}, ${d.getFullYear()}`;
}

export function formatDuration(ms: number) {
  const totalSeconds = Math.floor(ms / 1000);
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;

  if (hours > 0) {
    return `${hours}h ${minutes}m`;
  }

  return `${minutes}m ${seconds}s`;
}

export function formatTrackDuration(ms: number) {
  if (!Number.isFinite(ms) || ms <= 0) {
    return "";
  }

  const totalSeconds = Math.floor(ms / 1000);
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;

  return `${minutes}:${seconds.toString().padStart(2, "0")}`;
}

export function formatBitRate(bitRate: number) {
  return `${Math.round(bitRate / 1000)} kbps`;
}

// For a current-time/duration pair, pass `forceHours` on the current time so
// the readout keeps its width when playback crosses the hour.
export function formatTimecode(
  seconds: number,
  options?: { forceHours?: boolean },
) {
  if (!isFinite(seconds) || seconds < 0) return "0:00";

  const total = Math.floor(seconds);
  const hours = Math.floor(total / 3600);
  const mins = Math.floor((total % 3600) / 60);
  const secs = total % 60;

  if (hours > 0 || options?.forceHours) {
    return `${hours}:${mins.toString().padStart(2, "0")}:${secs
      .toString()
      .padStart(2, "0")}`;
  }

  return `${mins}:${secs.toString().padStart(2, "0")}`;
}

export function formatSpokenTime(seconds: number) {
  if (!isFinite(seconds) || seconds < 0) return "0 seconds";

  const total = Math.floor(seconds);
  const hours = Math.floor(total / 3600);
  const mins = Math.floor((total % 3600) / 60);
  const secs = total % 60;

  const parts: string[] = [];
  if (hours > 0) parts.push(pluralize(hours, "hour"));
  if (mins > 0) parts.push(pluralize(mins, "minute"));
  if (secs > 0 || parts.length === 0) parts.push(pluralize(secs, "second"));

  return parts.join(" ");
}

function hourMinuteText(totalMinutes: number): string {
  const hours = Math.floor(totalMinutes / 60);
  const minutes = totalMinutes % 60;

  const parts: string[] = [];
  if (hours > 0) parts.push(`${hours} hr`);
  if (minutes > 0) parts.push(`${minutes} min`);

  return parts.join(" ");
}

function hourMinuteSpoken(totalMinutes: number): string {
  const hours = Math.floor(totalMinutes / 60);
  const minutes = totalMinutes % 60;

  const parts: string[] = [];
  if (hours > 0) parts.push(pluralize(hours, "hour"));
  if (minutes > 0) parts.push(pluralize(minutes, "minute"));

  return parts.join(" ");
}

export function formatRuntimeMinutes(
  minutes: number | null | undefined,
): string | null {
  if (minutes == null || !Number.isFinite(minutes) || minutes <= 0) return null;
  const totalMinutes = Math.floor(minutes);
  if (totalMinutes <= 0) return null;

  return hourMinuteText(totalMinutes);
}

export function formatSpokenRuntimeMinutes(
  minutes: number | null | undefined,
): string | null {
  if (minutes == null || !Number.isFinite(minutes) || minutes <= 0) return null;
  const totalMinutes = Math.floor(minutes);
  if (totalMinutes <= 0) return null;

  return hourMinuteSpoken(totalMinutes);
}

type TimeLeftLabel = { text: string; spoken: string };

/**
 * Screen readers read "hr"/"min" inconsistently, hence the spoken form.
 * Seconds appear only inside the last minute: both surfaces read the position
 * once, so a seconds field would only ever be stale.
 */
export function formatTimeLeft(
  progressSec: number,
  durationSec: number,
): TimeLeftLabel {
  const remaining = durationSec - progressSec;
  const totalSeconds = Number.isFinite(remaining)
    ? Math.max(0, Math.ceil(remaining))
    : 0;

  // Rounding first keeps 59.5 s reading "1 min left", not "60 sec left".
  if (totalSeconds < 60) {
    const seconds = Math.max(1, totalSeconds);

    return {
      text: `${seconds} sec left`,
      spoken: `${pluralize(seconds, "second")} left`,
    };
  }

  const totalMinutes = Math.ceil(totalSeconds / 60);

  return {
    text: `${hourMinuteText(totalMinutes)} left`,
    spoken: `${hourMinuteSpoken(totalMinutes)} left`,
  };
}

export function formatCurrency(amount: number): string {
  if (!amount) return "-";
  return usdCurrencyFormatter.format(amount);
}

const EXTRA_VIDEO_TYPE_LABELS: Record<string, string> = {
  trailer: "Trailer",
  teaser: "Teaser",
  clip: "Clip",
  featurette: "Featurette",
  behind_the_scenes: "Behind the scenes",
  special_feature: "Special feature",
  opening_credits: "Opening credits",
  bloopers: "Bloopers",
  documentary: "Documentary",
};

export function formatExtraVideoType(type: string): string {
  const key = type.trim().toLowerCase().replace(/-/g, "_");
  if (EXTRA_VIDEO_TYPE_LABELS[key]) return EXTRA_VIDEO_TYPE_LABELS[key];
  return key
    .split("_")
    .filter(Boolean)
    .map(capitalize)
    .join(" ");
}

function isYouTubeExtraVideoSite(site: string): boolean {
  return site.trim().toLowerCase() === "youtube";
}

function extraVideoTypeSortRank(type: string): number {
  const key = type.trim().toLowerCase().replace(/-/g, "_");
  switch (key) {
    case "trailer":
      return 0;
    case "special_feature":
      return 1;
    case "other":
      return 2;
    default:
      return 3;
  }
}

export function prepareYouTubeExtrasForDisplay<
  T extends { title: string; type: string; site: string },
>(videos: T[]): T[] {
  return videos.filter(v => isYouTubeExtraVideoSite(v.site)).sort(
    (a, b) => {
      const byType =
        extraVideoTypeSortRank(a.type) - extraVideoTypeSortRank(b.type);
      if (byType !== 0) return byType;
      return a.title.localeCompare(b.title, undefined, { sensitivity: "base" });
    },
  );
}

export function sortLibraryCrewForDisplay(
  a: LibraryMovieCrewType,
  b: LibraryMovieCrewType,
): number {
  const byDept = a.department.localeCompare(b.department, undefined, {
    sensitivity: "base",
  });
  if (byDept !== 0) return byDept;
  const byJob = a.job.localeCompare(b.job, undefined, { sensitivity: "base" });
  if (byJob !== 0) return byJob;
  return a.artist_name.localeCompare(b.artist_name, undefined, {
    sensitivity: "base",
  });
}

export function seasonLabel(seasonNumber: number): string {
  return seasonNumber === 0 ? "Specials" : `Season ${seasonNumber}`;
}

export function episodeCode(seasonNumber: number, episodeNumber: number): string {
  return `S${seasonNumber} E${episodeNumber}`;
}

export function episodeTitle(
  showName: string,
  seasonNumber: number,
  episodeNumber: number,
  episodeName: string,
): string {
  return `${showName} · ${episodeCode(seasonNumber, episodeNumber)} · ${episodeName}`;
}

export function chapterLabel(
  title: string | null | undefined,
  index: number,
): string {
  return title?.trim() || `Chapter ${index + 1}`;
}

export function capitalize(value: string): string {
  return value.charAt(0).toUpperCase() + value.slice(1);
}

/** Never matched by prefix, so "fil" (Filipino) cannot read as Finnish. */
export function formatLanguageName(
  raw: string | undefined,
): string | undefined {
  const code = raw?.trim().toLowerCase();
  if (!code) return undefined;
  const primary = code.split(/[-_]/)[0];
  const twoLetter = primary.length === 3 ? ISO_639_2_TO_1[primary] : primary;
  const name = twoLetter?.length === 2 ? LANGUAGE_NAMES[twoLetter] : undefined;
  if (name) return name;
  return code.length <= 3 ? code.toUpperCase() : capitalize(code);
}

export function pluralize(count: number, noun: string): string {
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

export function nounForCount(
  count: number,
  noun: { singular: string; plural: string },
): string {
  return count === 1 ? noun.singular : noun.plural;
}

export function watchProgressPercent(
  progressSec: number,
  durationSec: number,
): number {
  if (!(durationSec > 0)) return 0;

  return Math.min(100, Math.max(0, Math.round((progressSec / durationSec) * 100)));
}
