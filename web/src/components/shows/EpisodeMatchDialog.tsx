import { useId, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import BusyButton from "@/components/shared/BusyButton";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { RadioCard } from "@/components/ui/radio-card";
import { Spinner } from "@/components/ui/spinner";
import { focusDialogRestoreTarget } from "@/hooks/useDialogFocusRestore";
import { useFocusHandoff } from "@/hooks/useFocusHandoff";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { matchShowEpisode } from "@/lib/api";
import {
  DIALOG_SCROLL_BODY_CLASS,
  DIALOG_SCROLL_CONTENT_CLASS,
  DIALOG_SCROLL_HEADER_CLASS,
} from "@/lib/constants";
import { episodeCode, formatDate, pluralize, seasonLabel } from "@/lib/format";
import { apiErrorMessage } from "@/lib/is-api-failure";
import { invalidateLibraryQueries } from "@/lib/library-cache";
import { showEpisodeTmdbCandidatesQueryOpts } from "@/lib/query-opts";
import { handleRadioListKey } from "@/lib/radio-list";
import { showActionFailed, showUpdated } from "@/lib/toast-helpers";
import type { ShowEpisodeTmdbCandidatesDataType } from "@/types/shows";

type EpisodeMatchDialogProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef: RefObject<HTMLElement | null>;
  episodeId: number;
  /** The local code, such as "S4 E1": it does not change with the match. */
  localCode: string;
  episodeName: string;
};

type Candidate = {
  key: string;
  tmdbId: number;
  seasonNumber: number;
  episodeNumber: number;
  name: string;
  airDate: string;
};

const ALL_SEASONS = "all";
const FAILURE = "fix episode match";

const candidateKey = (seasonNumber: number, episodeNumber: number) =>
  `${seasonNumber}-${episodeNumber}`;

const foldTitle = (title: string) =>
  title.normalize("NFD").replace(/\p{Diacritic}/gu, "").toLowerCase();

export default function EpisodeMatchDialog({
  open,
  onOpenChange,
  restoreFocusRef,
  episodeId,
  localCode,
  episodeName,
}: EpisodeMatchDialogProps) {
  const titleRef = useRef<HTMLHeadingElement>(null);
  const queryClient = useQueryClient();

  const mutation = useSessionMutation({
    networkMode: "always",
    // One at a time per episode: the reader can leave the page during a save
    // and come back, and the server applies picks in the order TMDB answers.
    scope: { id: `episode-match-${episodeId}` },
    mutationFn: (candidate: Candidate) =>
      matchShowEpisode(episodeId, {
        tmdb_id: candidate.tmdbId,
        tmdb_season_number: candidate.seasonNumber,
        tmdb_episode_number: candidate.episodeNumber,
      }),
    onError: () => showActionFailed(FAILURE),
    onSuccess: (response, candidate) => {
      if (response.error) {
        showActionFailed(FAILURE, response);
        // TMDB's list may have changed under the dialog: read it again.
        void queryClient.invalidateQueries({
          queryKey: showEpisodeTmdbCandidatesQueryOpts(episodeId).queryKey,
        });
        return;
      }
      invalidateLibraryQueries(queryClient, "shows");
      showUpdated("Episode match", `${localCode} now uses “${candidate.name}”.`);
      onOpenChange(false);
    },
  });
  return (
    <Dialog open={open} busy={mutation.isPending} onOpenChange={onOpenChange}>
      <DialogContent
        size="2xl"
        className={DIALOG_SCROLL_CONTENT_CLASS}
        // The title, not Close: the fields are missing while the list loads.
        onOpenAutoFocus={event => {
          event.preventDefault();
          queueMicrotask(() => {
            titleRef.current?.focus();
          });
        }}
        onCloseAutoFocus={event => {
          event.preventDefault();
          focusDialogRestoreTarget(restoreFocusRef.current);
        }}
      >
        <DialogHeader className={DIALOG_SCROLL_HEADER_CLASS}>
          {/* Focused from script on open, so no ring (§1.7). */}
          <DialogTitle ref={titleRef} tabIndex={-1} className="focus:outline-hidden">
            Fix Episode Match
          </DialogTitle>
          <DialogDescription>
            Pick the TMDB episode for {localCode} “{episodeName}”. Its title,
            description, image and credits come from the episode you pick; its
            number, file and watch history stay as they are.
          </DialogDescription>
        </DialogHeader>
        <div className={DIALOG_SCROLL_BODY_CLASS}>
          <EpisodeMatchPicker
            episodeId={episodeId}
            open={open}
            titleRef={titleRef}
            saving={mutation.isPending}
            onConfirm={mutation.mutate}
          />
        </div>
      </DialogContent>
    </Dialog>
  );
}

type EpisodeMatchPickerProps = {
  episodeId: number;
  /** False while the dialog fades out after a close. */
  open: boolean;
  titleRef: RefObject<HTMLElement | null>;
  saving: boolean;
  onConfirm: (candidate: Candidate) => void;
};

/** Mounted only while the dialog is open, so each opening starts clean. */
function EpisodeMatchPicker({
  episodeId,
  open,
  titleRef,
  saving,
  onConfirm,
}: EpisodeMatchPickerProps) {
  const { data, dataUpdatedAt, isPending, refetch } = useQuery(
    showEpisodeTmdbCandidatesQueryOpts(episodeId),
  );
  // The last list that loaded, held during a save. A later read can fail or
  // come back empty, and what replaced the list would take the pick, the
  // filters and the focused button away.
  const [listed, setListed] = useState<ShowEpisodeTmdbCandidatesDataType | null>(null);
  if (!saving && data?.error === false && data.data !== listed) setListed(data.data);

  if (isPending) {
    return (
      <div className="flex justify-center py-8" role="status" aria-live="polite">
        <Spinner size="lg" tone="primary" aria-hidden="true" />
        <span className="sr-only">Loading TMDB episodes</span>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      {data?.error !== false && !saving && (
        <LoadErrorAlert
          // A new alert for each failed read, so a screen reader says it again.
          key={dataUpdatedAt}
          message={apiErrorMessage(data, "Couldn’t load the TMDB episodes.")}
          onRetry={() => {
            // Either answer takes the pressed button away.
            titleRef.current?.focus();
            void refetch();
          }}
        />
      )}
      {listed && (
        <EpisodeMatchList
          candidates={listed}
          open={open}
          titleRef={titleRef}
          saving={saving}
          onConfirm={onConfirm}
        />
      )}
    </div>
  );
}

type EpisodeMatchListProps = {
  candidates: ShowEpisodeTmdbCandidatesDataType;
  open: boolean;
  titleRef: RefObject<HTMLElement | null>;
  saving: boolean;
  onConfirm: (candidate: Candidate) => void;
};

function EpisodeMatchList({
  candidates: { episode, seasons },
  open,
  titleRef,
  saving,
  onConfirm,
}: EpisodeMatchListProps) {
  const pickerId = useId().replace(/:/g, "");
  const listRef = useRef<HTMLDivElement>(null);
  // A refused save reads the list again, and the pick can be gone from it,
  // which disables "Use This Match": the title holds focus and gives it back.
  // Not while the dialog fades out: focus is on its way to the row's menu.
  useFocusHandoff(listRef, titleRef, { returns: open });
  const [title, setTitle] = useState("");
  const [pickedSeason, setPickedSeason] = useState<string | null>(null);
  // The pick is TMDB's id, so it stays on its episode when the list reloads.
  const [pickedId, setPickedId] = useState<number | null>(null);

  const all: Candidate[] = seasons.flatMap(season =>
    season.episodes.map(candidate => ({
      key: candidateKey(season.season_number, candidate.episode_number),
      tmdbId: candidate.tmdb_id,
      seasonNumber: season.season_number,
      episodeNumber: candidate.episode_number,
      name: candidate.name || `Episode ${candidate.episode_number}`,
      airDate: candidate.air_date,
    })),
  );

  // By TMDB's id, not by number: TMDB may have renumbered the season since.
  const matched = episode.tmdb_id.Valid;
  const current = matched
    ? all.find(candidate => candidate.tmdbId === episode.tmdb_id.Int64)
    : undefined;

  // Opens on the season that holds the current match, else the local one.
  const homeSeason = String(current?.seasonNumber ?? episode.season_number);
  const lists = (wanted: string) => seasons.some(season => String(season.season_number) === wanted);
  // A season picked before the list was read again may be gone from it.
  const keepsPickedSeason =
    pickedSeason !== null && (pickedSeason === ALL_SEASONS || lists(pickedSeason));
  let season = lists(homeSeason) ? homeSeason : ALL_SEASONS;
  if (keepsPickedSeason) season = pickedSeason;

  const wanted = foldTitle(title.trim());
  const shown = all.filter(
    candidate =>
      (season === ALL_SEASONS || String(candidate.seasonNumber) === season) &&
      foldTitle(candidate.name).includes(wanted),
  );
  const selectedId = pickedId ?? current?.tmdbId;
  const selected = shown.find(candidate => candidate.tmdbId === selectedId);

  const inputId = (candidate: Candidate) => `${pickerId}-${candidate.key}`;
  const noteId = `${pickerId}-current`;

  const handleArrowKey = (
    event: KeyboardEvent<HTMLInputElement>,
    index: number,
  ) =>
    handleRadioListKey(event, shown, index, {
      inputId,
      onSelect: candidate => setPickedId(candidate.tmdbId),
    });

  let currentNote = "Not matched to a TMDB episode yet.";
  if (current) {
    currentNote = `Current match: ${episodeCode(current.seasonNumber, current.episodeNumber)} “${current.name}”.`;
  } else if (matched) {
    currentNote = `Current match: an episode TMDB no longer lists (it was ${episodeCode(episode.tmdb_season_number.Int64, episode.tmdb_episode_number.Int64)}).`;
  }

  if (all.length === 0) {
    return (
      <div className="space-y-4">
        <p className="text-sm text-muted-foreground">{currentNote}</p>
        <p className="py-6 text-center text-sm text-muted-foreground">
          TMDB lists no episodes for this show.
        </p>
      </div>
    );
  }

  const count = pluralize(shown.length, "episode");

  // min-w-0 here and on the fieldset, or a long title pushes the dialog past a
  // phone's edge.
  return (
    <div ref={listRef} className="min-w-0 space-y-4">
      <LiveAnnouncer message={`${count} listed`} />
      <p className="text-sm text-muted-foreground">{currentNote}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        <div>
          <Label htmlFor={`${pickerId}-title`} tone="muted">Title</Label>
          <Input
            id={`${pickerId}-title`}
            value={title}
            // Another filter would hide the pick that is being saved.
            busy={saving}
            onChange={event => setTitle(event.target.value)}
            className="mt-1"
            autoComplete="off"
          />
        </div>
        <div>
          <Label htmlFor={`${pickerId}-season`} tone="muted">Season</Label>
          <NativeSelect
            id={`${pickerId}-season`}
            value={season}
            busy={saving}
            onChange={event => setPickedSeason(event.target.value)}
            className="mt-1"
          >
            <option value={ALL_SEASONS}>All seasons</option>
            {seasons.map(option => (
              <option key={option.season_number} value={option.season_number}>
                {seasonLabel(option.season_number)}
              </option>
            ))}
          </NativeSelect>
        </div>
      </div>
      <fieldset className="min-w-0 space-y-2">
        <legend className="sr-only">TMDB episodes</legend>
        <p className="text-sm text-muted-foreground">{count}</p>
        {shown.length > 0 && (
          <ul className="max-h-72 space-y-2 overflow-y-auto">
            {shown.map((candidate, index) => {
              const isCurrent = candidate === current;
              return (
                <RadioCard
                  key={candidate.key}
                  as="li"
                  id={inputId(candidate)}
                  name={`${pickerId}-episode`}
                  checked={candidate === selected}
                  busy={saving}
                  onChange={() => setPickedId(candidate.tmdbId)}
                  onKeyDown={event => handleArrowKey(event, index)}
                  aria-describedby={isCurrent ? noteId : undefined}
                  footer={
                    isCurrent ? (
                      <p id={noteId} className="px-2 pb-2 text-sm text-primary">
                        The current match.
                      </p>
                    ) : null
                  }
                >
                  <div className="min-w-0 flex-1">
                    <p className="truncate font-medium text-foreground">
                      <span className="text-muted-foreground">
                        {episodeCode(candidate.seasonNumber, candidate.episodeNumber)}
                      </span>{" "}
                      {candidate.name}
                    </p>
                    {candidate.airDate && (
                      <p className="mt-0.5 text-xs text-muted-foreground">
                        <time dateTime={candidate.airDate}>{formatDate(candidate.airDate)}</time>
                      </p>
                    )}
                  </div>
                </RadioCard>
              );
            })}
          </ul>
        )}
      </fieldset>
      <BusyButton
        onClick={() => {
          if (selected) onConfirm(selected);
        }}
        busy={saving}
        busyLabel="Saving match…"
        disabled={!selected}
        variant="accent"
        className="w-full"
      >
        Use This Match
      </BusyButton>
    </div>
  );
}
