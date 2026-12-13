import { Skeleton } from "@/components/ui/skeleton";
import { useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Check, MoreVertical, Play, Search, Tv } from "lucide-react";
import EmptyState from "@/components/shared/EmptyState";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import WatchProgressBar from "@/components/shared/WatchProgressBar";
import EpisodeMatchDialog from "@/components/shows/EpisodeMatchDialog";
import EpisodeWatchedToggle from "@/components/shows/EpisodeWatchedToggle";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  DETAIL_TRACK_LIST_CONTAINER_CLASS,
  MOTION_LOADING_STATE_CLASS,
  TMDB_STILL_SIZE,
} from "@/lib/constants";
import { episodeResumeProgress } from "@/lib/episode-playback";
import {
  episodeCode,
  formatDate,
  formatRuntimeMinutes,
  formatTimeLeft,
  pluralize,
  seasonLabel,
} from "@/lib/format";
import { apiErrorMessage } from "@/lib/is-api-failure";
import { unwrapInt, unwrapString } from "@/lib/nullable";
import { showSeasonEpisodesQueryOpts } from "@/lib/query-opts";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import { cn } from "@/lib/utils";
import type { ShowEpisodeType } from "@/types/shows";

type ShowSeasonEpisodeListProps = {
  showId: number;
  seasonNumber: number;
  /** Adds each row's "More actions" menu. */
  isAdmin?: boolean;
};

const LIST_CLASS = cn(
  DETAIL_TRACK_LIST_CONTAINER_CLASS,
  "list-none divide-y divide-border/60",
);
const ROW_CLASS = "flex gap-3 p-3 sm:gap-4 sm:p-4";
const STILL_CLASS =
  "relative aspect-video w-32 shrink-0 overflow-hidden rounded-md bg-muted sm:w-40";

type EpisodeRowProps = {
  showId: number;
  seasonNumber: number;
  episode: ShowEpisodeType;
  isAdmin: boolean;
};

type EpisodeAdminMenuProps = {
  episodeId: number;
  code: string;
  name: string;
};

function EpisodeAdminMenu({ episodeId, code, name }: EpisodeAdminMenuProps) {
  const [isMatchOpen, setIsMatchOpen] = useState(false);
  const buttonRef = useRef<HTMLButtonElement | null>(null);
  const dialogOwnsFocusRef = useRef(false);

  return (
    <>
      <DropdownMenu
        // A menu reopened while it fades out never ran its focus return.
        onOpenChange={open => {
          if (open) dialogOwnsFocusRef.current = false;
        }}
      >
        <DropdownMenuTrigger asChild>
          <Button
            ref={buttonRef}
            type="button"
            variant="ghost-muted"
            size="icon"
            className="min-h-10 min-w-10 touch-manipulation"
            aria-label={`More actions for ${code}`}
          >
            <MoreVertical className="size-4" aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="end"
          // The closed menu focuses its trigger once it has faded out. After
          // Fix Match the dialog returns focus itself, before or after that.
          onCloseAutoFocus={event => {
            if (!dialogOwnsFocusRef.current) return;
            dialogOwnsFocusRef.current = false;
            event.preventDefault();
          }}
        >
          <DropdownMenuItem
            onClick={() => {
              dialogOwnsFocusRef.current = true;
              setIsMatchOpen(true);
            }}
          >
            <Search className="mr-2 size-4" aria-hidden="true" />
            Fix Match…
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <EpisodeMatchDialog
        open={isMatchOpen}
        onOpenChange={setIsMatchOpen}
        restoreFocusRef={buttonRef}
        episodeId={episodeId}
        localCode={code}
        episodeName={name}
      />
    </>
  );
}

function EpisodeRow({ showId, seasonNumber, episode, isAdmin }: EpisodeRowProps) {
  const stillPath = unwrapString(episode.still_path);
  const stillUrl = buildTmdbImageUrl(stillPath, TMDB_STILL_SIZE);
  const overview = unwrapString(episode.overview);
  const airDate = unwrapString(episode.air_date);
  const runtime = formatRuntimeMinutes(unwrapInt(episode.tmdb_runtime));
  const headingId = `episode-${episode.id}-title`;
  const code = episodeCode(seasonNumber, episode.episode_number);
  const resume = episodeResumeProgress(episode);
  const metaParts: { key: string; node: ReactNode }[] = [];
  if (runtime) metaParts.push({ key: "runtime", node: runtime });
  if (airDate) {
    metaParts.push({
      key: "air-date",
      node: <time dateTime={airDate}>{formatDate(airDate)}</time>,
    });
  }
  if (resume) {
    const timeLeft = formatTimeLeft(resume.progressSec, resume.durationSec);
    metaParts.push({
      key: "left",
      node: (
        <>
          <span className="sr-only">{timeLeft.spoken}</span>
          <span aria-hidden="true">{timeLeft.text}</span>
        </>
      ),
    });
  }

  return (
    <article className={ROW_CLASS} aria-labelledby={headingId}>
      <div className={STILL_CLASS}>
        {stillUrl !== "" ? (
          <img
            src={stillUrl}
            alt=""
            loading="lazy"
            decoding="async"
            className="size-full object-cover"
          />
        ) : (
          <div className="flex size-full items-center justify-center">
            <Tv className="size-5 text-muted-foreground" aria-hidden="true" />
          </div>
        )}
        {resume && (
          <WatchProgressBar
            progressSec={resume.progressSec}
            durationSec={resume.durationSec}
            trackClassName="bg-black/40"
            className="absolute inset-x-0 bottom-0 rounded-none"
          />
        )}
      </div>

      <div className="min-w-0 flex-1">
        {/* h4: the season heading above this list is the h3. */}
        <h4
          id={headingId}
          className="text-sm font-semibold wrap-break-word text-foreground sm:text-base"
        >
          <span className="text-muted-foreground">{episode.episode_number}.</span>{" "}
          {episode.name}
        </h4>

        {(metaParts.length > 0 || episode.watched) && (
          <p className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
            {metaParts.map((part, index) => (
              <span key={part.key} className="contents">
                {index > 0 && <span aria-hidden="true">·</span>}
                <span>{part.node}</span>
              </span>
            ))}
            {episode.watched && (
              <Badge variant="outline">
                <Check className="size-3 text-success" aria-hidden="true" />
                Watched
              </Badge>
            )}
          </p>
        )}

        {overview && (
          <p className="mt-1.5 line-clamp-2 text-sm/relaxed text-muted-foreground">
            {overview}
          </p>
        )}
      </div>

      <div className="flex shrink-0 flex-col items-end gap-1 sm:flex-row sm:items-start">
        <Link
          to="/tv-shows/$id/episodes/$episodeId/play"
          params={{ id: String(showId), episodeId: String(episode.id) }}
          search={{ start: 0, audio_track: 0 }}
          className={cn(
            buttonVariants({ variant: "accent", size: "icon" }),
            "min-h-10 min-w-10 touch-manipulation rounded-full",
          )}
          aria-label={`${resume ? "Resume" : "Play"} ${code} ${episode.name}`}
        >
          <Play className="size-4 fill-current" aria-hidden="true" />
        </Link>
        <EpisodeWatchedToggle
          showId={showId}
          seasonNumber={seasonNumber}
          episodeId={episode.id}
          watched={episode.watched}
          episodeCode={code}
        />
        {isAdmin && (
          <EpisodeAdminMenu
            episodeId={episode.id}
            code={code}
            name={episode.name}
          />
        )}
      </div>
    </article>
  );
}

/** On the real row geometry, so arrival shifts nothing. */
export function EpisodeRowsPlaceholder() {
  return (
    <ul className={LIST_CLASS} aria-hidden="true">
      {[0, 1, 2].map(row => (
        <li key={row} className={ROW_CLASS}>
          <div className={cn(STILL_CLASS, "bg-muted")} />
          <div className="min-w-0 flex-1 space-y-2">
            <Skeleton className="h-4 w-2/3" />
            <Skeleton className="h-3 w-1/3" />
            <Skeleton className="h-3 w-full" />
          </div>
        </li>
      ))}
    </ul>
  );
}

/** Own query and states, so a season switch does not blank the page. */
export default function ShowSeasonEpisodeList({
  showId,
  seasonNumber,
  isAdmin = false,
}: ShowSeasonEpisodeListProps) {
  const { data, isPending, isError, refetch } = useQuery(
    showSeasonEpisodesQueryOpts(showId, seasonNumber),
  );

  const label = seasonLabel(seasonNumber);

  let body;
  let announcement = "";
  if (isPending) {
    body = (
      <SkeletonStatus label="Loading episodes" className={MOTION_LOADING_STATE_CLASS}>
        <EpisodeRowsPlaceholder />
      </SkeletonStatus>
    );
  } else if (isError || data.error) {
    const message = apiErrorMessage(
      data,
      "Couldn’t load episodes.",
    );
    // A role="alert": adding it to LiveAnnouncer would announce it twice.
    body = (
      <LoadErrorAlert
        message={message}
        onRetry={() => {
          void refetch();
        }}
      />
    );
  } else {
    const episodes = data.data?.episodes ?? [];
    announcement =
      episodes.length === 0
        ? `${label}: no episodes in this library`
        : `${label}: ${pluralize(episodes.length, "episode")} in this library`;

    body =
      episodes.length === 0 ? (
        <EmptyState
          icon={Tv}
          title="No episodes yet"
          description={`No episodes of ${label} are in this library.`}
          bordered
        />
      ) : (
        <ul
          className={LIST_CLASS}
          aria-label={`${label} episodes, ${episodes.length} in this library`}
        >
          {episodes.map(episode => (
            <li key={episode.id}>
              <EpisodeRow
                showId={showId}
                seasonNumber={seasonNumber}
                episode={episode}
                isAdmin={isAdmin}
              />
            </li>
          ))}
        </ul>
      );
  }

  return (
    <section className="mt-4" aria-labelledby="episodes-heading">
      <h3 id="episodes-heading" className="sr-only">
        {label} episodes
      </h3>
      <LiveAnnouncer message={announcement} />
      {body}
    </section>
  );
}
