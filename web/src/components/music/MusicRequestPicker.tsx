import { useId, useState, type KeyboardEvent, type ReactNode } from "react";
import { Disc3, Music, Search, User } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Spinner } from "@/components/ui/spinner";
import { RadioCard } from "@/components/ui/radio-card";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import { pluralize } from "@/lib/format";
import { showActionFailed, showInfo } from "@/lib/toast-helpers";
import { handleRadioListKey } from "@/lib/radio-list";
import type { ApiResponseType } from "@/types/api";

/**
 * Deliberately not shared with `movies/TmdbMoviePicker`, which looks similar
 * and is not: it takes year and TMDB-id fields, marks results already in the
 * library as unselectable, and rethrows from `onConfirm` where this swallows
 * into a toast. Those are behaviors, not styling.
 */
export type MusicRequestKind = "album" | "track" | "musician";

/** What the picker itself reads off a result; each kind carries more. */
export type MusicRequestResult = {
  title: string;
  artist_names: string[];
  cover_url: string;
};

/**
 * A search: the album kind adds the artist when one was typed; the musician
 * kind's title is the artist's name.
 */
export type MusicRequestSearch = { title: string; artist?: string };

const KIND_COPY = {
  album: {
    label: "Album title",
    artistLabel: "Artist (optional)",
    search: "Search",
    searchAction: "search albums",
    legend: "Album results",
    empty: "No album matches found",
    icon: Disc3,
  },
  track: {
    label: "Track title",
    artistLabel: null,
    search: "Search Spotify",
    searchAction: "search Spotify",
    legend: "Spotify track results",
    empty: "No Spotify track matches found",
    icon: Music,
  },
  musician: {
    label: "Artist name",
    artistLabel: null,
    search: "Search",
    searchAction: "search artists",
    legend: "Artist results",
    empty: "No artist matches found",
    icon: User,
  },
} as const;

type MusicRequestPickerProps<T extends MusicRequestResult> = {
  kind: MusicRequestKind;
  confirmLabel: string;
  /** What the failure toast says could not be done when onConfirm throws. */
  confirmAction?: string;
  initialTitle: string;
  /** The album kind's artist field, prefilled. */
  initialArtist?: string;
  searchFn: (
    body: MusicRequestSearch,
  ) => Promise<ApiResponseType<{ results: T[] }>>;
  onConfirm: (result: T) => Promise<void>;
  /** The result's id at its provider, unique within one search. */
  getResultId: (result: T) => string;
  /** The card's last line, naming the provider and the id there. */
  getProviderLine: (result: T) => string;
  /** Parenthetical after the title: a release year, or a duration. */
  getTitleSuffix: (result: T) => string;
  /**
   * The line under the title; the artists by default. An empty string
   * leaves it out.
   */
  getSubtitle?: (result: T) => string;
  /** Muted lines under the artists row, above the provider line. */
  renderDetails?: (result: T) => ReactNode;
  /** Extra content below the card, e.g. an already-in-library note. */
  renderResultMeta?: (result: T) => ReactNode;
};

export default function MusicRequestPicker<T extends MusicRequestResult>({
  kind,
  confirmLabel,
  confirmAction = "send request",
  initialTitle,
  initialArtist = "",
  searchFn,
  onConfirm,
  getResultId,
  getProviderLine,
  getTitleSuffix,
  getSubtitle = artistsLine,
  renderDetails,
  renderResultMeta,
}: MusicRequestPickerProps<T>) {
  const pickerId = useId().replace(/:/g, "");
  const [title, setTitle] = useState(initialTitle);
  const [artist, setArtist] = useState(initialArtist);
  const [results, setResults] = useState<T[]>([]);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [searching, setSearching] = useState(false);
  const [confirming, setConfirming] = useState(false);
  // The visible count is no live region, so a screen reader hears it here;
  // empty results and failures are toasts, which announce themselves.
  const [announcement, setAnnouncement] = useState({ text: "", key: 0 });

  const copy = KIND_COPY[kind];
  const trimmedTitle = title.trim();
  const trimmedArtist = artist.trim();
  const selectedResult =
    results.find(result => getResultId(result) === selectedId) ?? null;
  const canSearch = trimmedTitle.length > 0;
  const titleInputId = `${pickerId}-title`;
  const artistInputId = `${pickerId}-artist`;
  const resultsGroupName = `${pickerId}-${kind}-result`;
  const resultsLabelId = `${pickerId}-results-label`;

  function getResultInputId(id: string) {
    return `${pickerId}-${kind}-result-${id}`;
  }

  const handleResultArrowKey = (
    event: KeyboardEvent<HTMLInputElement>,
    currentIndex: number,
  ) =>
    handleRadioListKey(event, results, currentIndex, {
      inputId: result => getResultInputId(getResultId(result)),
      onSelect: result => setSelectedId(getResultId(result)),
    });

  async function handleSearch() {
    if (!canSearch) return;

    setSearching(true);
    setResults([]);
    setSelectedId(null);

    try {
      const response = await searchFn(
        copy.artistLabel && trimmedArtist
          ? { title: trimmedTitle, artist: trimmedArtist }
          : { title: trimmedTitle },
      );

      if (response.error || !response.data?.results) {
        showActionFailed(copy.searchAction, response.error ? response : undefined);
      } else {
        const found = response.data.results;
        setResults(found);
        if (found.length === 0) {
          showInfo(copy.empty);
        } else {
          setAnnouncement(previous => ({
            text: `${pluralize(found.length, "result")} found`,
            key: previous.key + 1,
          }));
        }
      }
    } catch {
      showActionFailed(
        copy.searchAction,
        "Unable to complete this search right now.",
      );
    }

    setSearching(false);
  }

  async function handleConfirm() {
    if (selectedResult == null) return;

    setConfirming(true);
    try {
      await onConfirm(selectedResult);
    } catch {
      showActionFailed(confirmAction, "Unable to complete this action right now.");
    }

    setConfirming(false);
  }

  // min-w-0 here and on the fieldset: a dialog's grid item and a fieldset are
  // otherwise as wide as the longest result title, truncated or not, which
  // pushed the dialog past a phone's edge.
  return (
    <div className="min-w-0 space-y-4">
      <LiveAnnouncer
        message={announcement.text}
        announcementKey={announcement.key}
      />
      <div className={copy.artistLabel ? "grid gap-4 sm:grid-cols-2" : undefined}>
        <div>
          <Label htmlFor={titleInputId} tone="muted">
            {copy.label}
          </Label>
          <Input
            id={titleInputId}
            value={title}
            onChange={event => setTitle(event.target.value)}
            className="mt-1"
            autoComplete="off"
            autoFocus
          />
        </div>
        {copy.artistLabel && (
          <div>
            <Label htmlFor={artistInputId} tone="muted">
              {copy.artistLabel}
            </Label>
            <Input
              id={artistInputId}
              value={artist}
              onChange={event => setArtist(event.target.value)}
              className="mt-1"
              autoComplete="off"
            />
          </div>
        )}
      </div>

      <Button
        onClick={handleSearch}
        disabled={searching || !canSearch}
        className="w-full"
      >
        {searching ? (
          <Spinner />
        ) : (
          <Search className="size-4" aria-hidden="true" />
        )}
        {searching ? "Searching..." : copy.search}
      </Button>

      {results.length > 0 && (
        <fieldset className="min-w-0 space-y-2">
          <legend id={resultsLabelId} className="sr-only">
            {copy.legend}
          </legend>
          <p className="text-sm text-muted-foreground">
            {pluralize(results.length, "result")} found
          </p>

          <ul className="max-h-72 space-y-2 overflow-y-auto">
            {results.map((result, index) => {
              const id = getResultId(result);
              const meta = renderResultMeta?.(result);

              return (
                <ResultCard
                  key={id}
                  details={renderDetails?.(result)}
                  fallbackIcon={copy.icon}
                  inputId={getResultInputId(id)}
                  meta={meta}
                  metaId={meta ? `${pickerId}-meta-${id}` : undefined}
                  name={resultsGroupName}
                  onKeyDown={event => handleResultArrowKey(event, index)}
                  onSelect={() => setSelectedId(id)}
                  providerLine={getProviderLine(result)}
                  result={result}
                  subtitle={getSubtitle(result)}
                  selected={selectedId === id}
                  titleSuffix={getTitleSuffix(result)}
                />
              );
            })}
          </ul>
        </fieldset>
      )}

      <Button
        onClick={handleConfirm}
        disabled={selectedResult == null || confirming}
        variant="accent"
        className="w-full"
      >
        {confirming && <Spinner />}
        {confirming ? `${confirmLabel}...` : confirmLabel}
      </Button>
    </div>
  );
}

function ResultCard({
  details,
  fallbackIcon: FallbackIcon,
  inputId,
  meta,
  metaId,
  name,
  onKeyDown,
  onSelect,
  providerLine,
  result,
  subtitle,
  selected,
  titleSuffix,
}: {
  details?: ReactNode;
  fallbackIcon: typeof Disc3;
  inputId: string;
  meta?: ReactNode;
  metaId?: string;
  name: string;
  onKeyDown: (event: KeyboardEvent<HTMLInputElement>) => void;
  onSelect: () => void;
  providerLine: string;
  result: MusicRequestResult;
  subtitle: string;
  selected: boolean;
  titleSuffix: string;
}) {
  // A MusicBrainz group with no cover in the archive answers its URL with
  // 404; the card then shows the icon, as for a result with no URL.
  const [coverFailed, setCoverFailed] = useState(false);

  return (
    <RadioCard
      as="li"
      id={inputId}
      name={name}
      checked={selected}
      onChange={onSelect}
      onKeyDown={onKeyDown}
      aria-describedby={metaId}
      footer={
        meta ? (
          <div id={metaId} className="px-2 pb-2 pl-21 text-sm">
            {meta}
          </div>
        ) : null
      }
    >
        {result.cover_url && !coverFailed ? (
          <img
            src={result.cover_url}
            alt=""
            className="size-20 shrink-0 rounded-sm object-cover"
            onError={() => setCoverFailed(true)}
          />
        ) : (
          <div className="flex size-20 shrink-0 items-center justify-center rounded-sm bg-accent">
            <FallbackIcon
              className="size-6 text-muted-foreground"
              aria-hidden="true"
            />
          </div>
        )}
        <div className="min-w-0 flex-1">
          <p className="truncate font-medium text-foreground">
            {result.title}
            {titleSuffix && (
              <span className="ml-1 text-muted-foreground">({titleSuffix})</span>
            )}
          </p>
          {subtitle && (
            <p className="mt-0.5 truncate text-sm text-muted-foreground">
              {subtitle}
            </p>
          )}
          {details}
          <p className="mt-1 text-xs text-muted-foreground">
            {providerLine}
          </p>
        </div>
    </RadioCard>
  );
}

function artistsLine(result: MusicRequestResult) {
  return result.artist_names.length > 0
    ? result.artist_names.join(", ")
    : "Unknown artist";
}
