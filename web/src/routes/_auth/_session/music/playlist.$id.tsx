import {
  lazy,
  Suspense,
  useDeferredValue,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createFileRoute } from "@tanstack/react-router";
import {
  InfiniteQueryObserver,
  noop,
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { showRemoved, showActionFailed } from "@/lib/toast-helpers";
import { Music, Clock, User, List } from "lucide-react";
import { Spinner } from "@/components/ui/spinner";
import TrackItem from "@/components/music/TrackItem";
import VirtualTrackList from "@/components/music/VirtualTrackList";
import PlaylistOwnerActions from "@/components/shared/PlaylistOwnerActions";
import DetailSkipLinks from "@/components/shared/DetailSkipLinks";
import MusicDetailArt from "@/components/music/MusicDetailArt";
import MusicDetailBackNav from "@/components/music/MusicDetailBackNav";
import PlayShuffleButtons from "@/components/music/PlayShuffleButtons";
import MusicDetailSkeleton from "@/components/music/MusicDetailSkeleton";
import MediaDetailGuard from "@/components/shared/MediaDetailGuard";
import InfiniteListFooter from "@/components/shared/InfiniteListFooter";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import RefreshErrorAlert from "@/components/shared/RefreshErrorAlert";

// Lazy: @dnd-kit is heavy.
const DraggableTrackList = lazy(() => import("@/components/music/DraggableTrackList"));
import {
  playlistDetailsQueryOpts,
  playlistTracksInfiniteQueryOpts,
  warmLikedTrackIds,
} from "@/lib/query-opts";
import { trackRowProps } from "@/lib/track-row-props";
import { getMediaImageUrl } from "@/lib/media-image-url";
import { unwrapString } from "@/lib/nullable";
import { removeTrackFromPlaylist, reorderPlaylistTracks } from "@/lib/api";
import { dedupeById } from "@/lib/audio-utils";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { useTrackPlaybackMatcher } from "@/hooks/useTrackPlaybackMatcher";
import {
  useVirtualizedInfiniteLoader,
  type FetchNextPage,
} from "@/hooks/useVirtualizedInfiniteLoader";
import { formatDuration, pluralize } from "@/lib/format";
import {
  DETAIL_PAGE_CONTENT_ENTER_CLASS,
  DETAIL_RAIL_HEADING_CLASS,
  DETAIL_TRACK_LIST_CONTAINER_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  MUSIC_DETAIL_ACTIONS_CLASS,
  MUSIC_DETAIL_HERO_ROW_CLASS,
} from "@/lib/constants";
import { playlistArtUrls } from "@/lib/playlist-art";
import { invalidatePlaylistContents } from "@/lib/playlist-kinds";
import { cn, handFocusOn } from "@/lib/utils";
import { apiErrorMessage } from "@/lib/is-api-failure";
import { parseRouteId } from "@/lib/route-id";
import { listenHead, routeHead } from "@/lib/route-head";
import type { PlayableTrackData } from "@/types/audio-player";
import type { PlaylistDetailResponseType, PlaylistTrackType } from "@/types/music";
import { loadStatic } from "@/lib/route-loads";

// Kept per track, or a mixed playlist shows the playlist's own name and cover
// for every track.
function playlistTrackToPlayableData(track: PlaylistTrackType): PlayableTrackData {
  return {
    id: track.id,
    title: track.title,
    duration: track.duration,
    codec: track.codec,
    mime_type: track.mime_type,
    bit_rate: track.bit_rate,
    album_id: track.album_id,
    musician_id: track.musician_id,
    album_cover: track.album_cover,
    musician_name: track.musician_name,
    album_title: track.album_title,
  };
}

function whenIdle<TResult extends { isFetching: boolean }>(observer: {
  getCurrentResult: () => TResult;
  subscribe: (listener: (result: TResult) => void) => () => void;
}): Promise<TResult> {
  return new Promise((resolve) => {
    const current = observer.getCurrentResult();
    if (!current.isFetching) {
      resolve(current);
      return;
    }
    const unsubscribe = observer.subscribe((result) => {
      if (result.isFetching) return;
      unsubscribe();
      resolve(result);
    });
  });
}

type PlaylistHeadData = { name: string; trackCount: number; duration: number };

const PLAYLIST_FALLBACK_HEAD = routeHead("Playlist");

function playlistHead(playlist: PlaylistHeadData | null | undefined) {
  if (!playlist) return PLAYLIST_FALLBACK_HEAD;
  return listenHead(
    playlist.name,
    `${pluralize(playlist.trackCount, "track")}, ${formatDuration(playlist.duration)}`,
    "playlist",
  );
}

export const Route = createFileRoute("/_auth/_session/music/playlist/$id")({
  loader: async ({ context, params }) => {
    const id = parseRouteId(params.id);
    if (id == null) return { playlist: null };

    // Its pages throw and retry, so the loader does not wait on them.
    void context.queryClient.infiniteQuery(playlistTracksInfiniteQueryOpts(id)).catch(noop);
    warmLikedTrackIds(context.queryClient);
    const res = await loadStatic(context.queryClient, playlistDetailsQueryOpts(id));
    if (res.error || !res.data.playlist) return { playlist: null };
    return {
      playlist: {
        name: res.data.playlist.name,
        trackCount: res.data.track_count,
        duration: res.data.duration,
      },
    };
  },
  head: ({ loaderData }) => playlistHead(loaderData?.playlist),
  pendingComponent: PlaylistDetailsSkeleton,
  component: PlaylistPage,
});

// The router's pending view and the guard's, so they cannot drift (§3.4).
function PlaylistDetailsSkeleton() {
  return <MusicDetailSkeleton variant="playlist" />;
}

function PlaylistPage() {
  const { id } = Route.useParams();
  const playlistId = parseRouteId(id);

  // A malformed id disables the query (zero sentinel); the guard rejects it.
  const { data, dataUpdatedAt, fetchStatus, isPending, isError, refetch } =
    useQuery(playlistDetailsQueryOpts(playlistId ?? 0));
  return (
    <MediaDetailGuard
      onRetry={() => void refetch()}
      id={playlistId}
      noun="playlist"
      back="musicPlaylists"
      isPending={isPending}
      isError={isError}
      data={data}
      payload={data?.error === false ? data.data : null}
      skeleton={<PlaylistDetailsSkeleton />}
    >
      {(loaded, id) => (
        <PlaylistContent
          key={id}
          playlistId={id}
          data={loaded}
          headerReadAt={dataUpdatedAt}
          headerAtRest={fetchStatus === "idle"}
        />
      )}
    </MediaDetailGuard>
  );
}

type PlaylistContentProps = {
  playlistId: number;
  data: PlaylistDetailResponseType;
  headerReadAt: number;
  headerAtRest: boolean;
};

function PlaylistContent({
  playlistId,
  data,
  headerReadAt,
  headerAtRest,
}: PlaylistContentProps) {
  const queryClient = useQueryClient();
  const audioPlayer = useAudioPlayerActions();
  const [isLoadingRest, setIsLoadingRest] = useState(false);

  const { playlist, is_owner, can_edit, owner, artwork } = data;
  const coverUrl = getMediaImageUrl(unwrapString(playlist.cover_image));
  const artUrls = playlistArtUrls(
    coverUrl ?? "",
    artwork.map(cover => getMediaImageUrl(cover) ?? "").filter(url => url !== ""),
  );
  const description = unwrapString(playlist.description);

  const {
    data: tracksData,
    error: tracksError,
    errorUpdatedAt: tracksFailedAt,
    fetchNextPage,
    fetchStatus: tracksFetchStatus,
    hasNextPage,
    isError: tracksFailed,
    isFetchingNextPage,
    isFetchNextPageError,
    isPending: tracksPending,
    isRefetchError: tracksRefreshFailed,
    refetch: refetchTracks,
  } = useInfiniteQuery(playlistTracksInfiniteQueryOpts(playlistId));

  // The server refuses a reorder that repeats a track. Only a whole list can be
  // reordered; until then the loader needs each page's rows.
  const loadedTracks = tracksData?.pages.flatMap((page) => page.tracks) ?? [];
  const allTracks = hasNextPage ? loadedTracks : dedupeById(loadedTracks);
  // A failed later page keeps the pages shown and offers its own retry.
  const tracksLoadFailed = tracksFailed && tracksData === undefined;

  // The header is read apart from the rows, and an edit made elsewhere can show
  // in one of them first. Both numbers come from the same read: the rows once
  // all of them are here.
  const rowCount = tracksData?.pages.at(-1)?.total;
  const { track_count: trackCount, duration } =
    rowCount === undefined || hasNextPage
      ? data
      : {
          track_count: rowCount,
          duration: allTracks.reduce((sum, track) => sum + track.duration, 0),
        };

  // Coming back to the tab reads only the header again. Each answer is compared
  // with the rows once, after any read of either under way. A failed read of
  // the rows has its own Try again.
  const comparedHeader = useRef(0);
  const bothAtRest = headerAtRest && rowCount !== undefined && tracksFetchStatus === "idle";
  const rowsDiffer = data.track_count !== rowCount || data.duration !== duration;
  const rowsOutdated = rowsDiffer && headerReadAt > tracksFailedAt;
  useEffect(() => {
    if (!bothAtRest || comparedHeader.current === headerReadAt) return;
    comparedHeader.current = headerReadAt;
    if (rowsOutdated) void refetchTracks({ cancelRefetch: false });
  }, [bothAtRest, rowsOutdated, headerReadAt, refetchTracks]);

  const [keepRowFocus] = useState(() => rowFocusKeeper());

  const removeTrackMutation = useSessionMutation({
    mutationFn: (trackId: number) => removeTrackFromPlaylist(playlistId, trackId),
    onSuccess: async result => {
      if (result.error) {
        showActionFailed("remove track", result);
        return;
      }
      showRemoved("Track", "from playlist");
      await invalidatePlaylistContents(queryClient, "music", [playlistId]);
    },
    onError: () => {
      showActionFailed("remove track");
    },
  });

  // A second removal of the same track would only fail once the first lands.
  const removeTrack = (trackId: number) => {
    if (removeTrackMutation.isPending && removeTrackMutation.variables === trackId) {
      return;
    }
    removeTrackMutation.mutate(trackId);
  };

  // Set in the render the drag ends in, so the drop animation lands on the new
  // slot.
  const [dropOrder, setDropOrder] = useState<number[] | null>(null);

  // Scoped so drags save in order; pending until the refetch lands, so the old
  // order never flashes.
  const reorderMutation = useSessionMutation({
    mutationFn: (trackIds: number[]) => reorderPlaylistTracks(playlistId, trackIds),
    scope: { id: `playlist-reorder-${playlistId}` },
    onSuccess: (result) => {
      if (result.error) showActionFailed("reorder tracks", result);
    },
    onError: () => {
      showActionFailed("reorder tracks");
    },
    onSettled: () => invalidatePlaylistContents(queryClient, "music", [playlistId]),
  });

  const reorderTracks = (trackIds: number[]) => {
    setDropOrder(trackIds);
    reorderMutation.mutate(trackIds, {
      onSettled: () => setDropOrder((current) => (current === trackIds ? null : current)),
    });
  };

  // Drains the remaining pages after playback started.
  // - fetchNextPage without throwOnError never rejects: read hasNextPage and
  //   isFetchNextPageError off its result, not this closure.
  // - An edit's refetch cancels the page in flight; a round that changes
  //   nothing ends the loop. Wait out others' fetches first, or asking for a
  //   page cancels them.
  // - Its own disabled observer keeps the query alive after unmount: with none
  //   the page in flight is cancelled and a false failure toasts. Disabled so
  //   subscribing never refetches; fetchNextPage ignores enabled.
  const loadRemainingTracks = async (isWanted: () => boolean) => {
    const drain = new InfiniteQueryObserver(queryClient, {
      ...playlistTracksInfiniteQueryOpts(playlistId),
      enabled: false,
    });
    const unsubscribe = drain.subscribe(() => {});

    let result: ReturnType<typeof drain.getCurrentResult>;
    while (true) {
      result = await whenIdle(drain);
      if (!result.hasNextPage || !isWanted()) break;

      const before = result;
      result = await drain.fetchNextPage();
      if (result.isFetchNextPageError) break;

      if (result.data === before.data && result.dataUpdatedAt === before.dataUpdatedAt) break;
    }

    // Not in a finally: fetchNextPage without throwOnError never rejects.
    unsubscribe();

    const pages = result.data?.pages ?? [];
    return {
      tracks: pages.flatMap((page) => page.tracks),
      // An edit during the drain changes it from the rendered count.
      total: pages.at(-1)?.total ?? trackCount,
      complete: result.data !== undefined && !result.hasNextPage,
    };
  };

  // A queue starts on the pages already loaded; the rest follows it here.
  // `action` words the toast when a page fails.
  const queueRemainingTracks = async (queueId: number, shuffle: boolean, action: string) => {
    const isLive = () => audioPlayer.isQueueLive(queueId);

    const { tracks, total, complete } = await loadRemainingTracks(isLive);

    // The reader left this queue: no shortfall toast about it.
    if (!isLive()) return;

    // "Shuffle all N": late tracks mix through the unplayed part, not the end.
    audioPlayer.extendQueue(
      tracks.map(playlistTrackToPlayableData),
      queueId,
      { reshuffleTail: shuffle },
    );

    if (!complete) {
      showActionFailed(action, `Only ${tracks.length} of ${total} tracks could be loaded.`);
    }
  };

  // No startTrackId: these restart even when the first track is current.
  const startPlaylistQueue = async (shuffle: boolean) => {
    const action = shuffle ? "shuffle playlist" : "play playlist";

    if (allTracks.length === 0) {
      showActionFailed(action, "The tracks are not loaded yet.");
      return;
    }

    const queueId = audioPlayer.playTracks(allTracks.map(playlistTrackToPlayableData), { shuffle });

    if (queueId === null || !hasNextPage) return;

    setIsLoadingRest(true);
    await queueRemainingTracks(queueId, shuffle, action);
    setIsLoadingRest(false);
  };

  // Raw rows keep each track's own cover and artist as the queue advances.
  // A row plays on through the pages the list has not loaded, as Play All
  // does, without the buttons' spinner: it is not their action.
  const playFromRow = (listed: PlaylistTrackType[], track: PlaylistTrackType) => {
    const queueId = audioPlayer.playTracks(
      listed.map(playlistTrackToPlayableData),
      { startTrackId: track.id },
    );

    if (queueId === null || !hasNextPage) return;

    // The row's track plays either way, so a failed page is not a failed play.
    void queueRemainingTracks(queueId, false, "load the rest of the playlist");
  };

  const handlePlayAll = () => {
    void startPlaylistQueue(false);
  };

  const handleShuffle = () => {
    void startPlaylistQueue(true);
  };
  return (
    <article
      className={cn(
        DETAIL_PAGE_CONTENT_ENTER_CLASS,
        "w-full min-w-0 overflow-x-hidden pb-6 sm:pb-10",
      )}
      aria-labelledby="playlist-name"
    >
      <DetailSkipLinks
        titleHref="#playlist-name"
        titleLabel="Skip to playlist info"
        sections={[allTracks.length > 0 && { href: "#tracks-heading", label: "Skip to tracks" }]}
      />
      <header className={MUSIC_DETAIL_HERO_ROW_CLASS}>
        <MusicDetailArt
          variant="playlist"
          src={artUrls[0] ?? ""}
          collage={artUrls}
          name={playlist.name}
        />
        <div className="flex max-w-full min-w-0 flex-1 flex-col overflow-hidden text-center lg:text-left">
          <h1
            id="playlist-name"
            tabIndex={-1}
            className={cn(
              "rounded-sm text-2xl font-bold text-foreground sm:truncate sm:text-3xl md:text-4xl lg:text-5xl",
              FOCUS_VISIBLE_RING_CLASS,
            )}
            title={playlist.name}
          >
            {playlist.name}
          </h1>
          {description && (
            <p className="mt-2 line-clamp-2 text-sm text-muted-foreground sm:mt-3 sm:line-clamp-none sm:text-base md:max-w-2xl">
              {description}
            </p>
          )}
          <ul
            className="mt-4 flex flex-wrap items-center justify-center gap-x-3 gap-y-2 text-xs text-muted-foreground sm:gap-x-4 sm:text-sm lg:justify-start lg:text-base"
            aria-label="Playlist statistics"
          >
            <li className="flex items-center gap-1.5">
              <Music className="size-4 text-muted-foreground" aria-hidden="true" />
              <span>{pluralize(trackCount, "track")}</span>
            </li>
            <li className="flex items-center gap-1.5">
              <Clock className="size-4 text-muted-foreground" aria-hidden="true" />
              <span>{formatDuration(duration)}</span>
            </li>
            {is_owner ? (
              <li className="flex items-center gap-1.5">
                <User className="size-4 text-primary" aria-hidden="true" />
                <span className="text-primary">Owner</span>
              </li>
            ) : (
              <li className="flex items-center gap-1.5">
                <User className="size-4 text-muted-foreground" aria-hidden="true" />
                <span>By {owner.name}</span>
              </li>
            )}
          </ul>
          {trackCount > 0 && (
            <div ref={keepFocusOffBody} className={MUSIC_DETAIL_ACTIONS_CLASS}>
              <PlayShuffleButtons
                playLabel="Play All"
                playAriaLabel={`Play all ${pluralize(trackCount, "track")}`}
                shuffleAriaLabel={`Shuffle all ${pluralize(trackCount, "track")}`}
                onPlay={handlePlayAll}
                onShuffle={handleShuffle}
                isLoading={isLoadingRest}
              />
            </div>
          )}
          {is_owner && (
            <PlaylistOwnerActions
              kind="music"
              playlist={playlist}
              className="mt-4 justify-center lg:-ml-2.5 lg:justify-start"
            />
          )}
        </div>
      </header>
      <section aria-labelledby="tracks-heading">
        <h2
          id="tracks-heading"
          tabIndex={-1}
          className={cn(DETAIL_RAIL_HEADING_CLASS, "flex items-center gap-2")}
        >
          <List className="size-5 text-primary" aria-hidden="true" />
          Tracks
        </h2>
        {tracksPending && (
          <div className="flex justify-center py-12">
            <Spinner size="xl" tone="primary" />
          </div>
        )}
        {tracksLoadFailed && (
          <LoadErrorAlert
            message={apiErrorMessage(tracksError, "Couldn’t load this playlist’s tracks.")}
            onRetry={() => void refetchTracks()}
          />
        )}
        <RefreshErrorAlert
          ref={keepFocusOffBody}
          isRefetchError={tracksRefreshFailed}
          fetchStatus={tracksFetchStatus}
          error={tracksError}
          fallback="Couldn’t refresh this playlist’s tracks."
          onRetry={() => void refetchTracks()}
        />
        {tracksData !== undefined && allTracks.length === 0 && (
          <div
            ref={keepRowFocus}
            className="rounded-xl border border-primary/10 bg-muted/30 py-12 text-center"
          >
            <div className="mx-auto mb-4 flex size-16 items-center justify-center rounded-full bg-linear-to-br from-muted via-muted to-primary/40">
              <Music className="size-6 text-primary/40" aria-hidden="true" />
            </div>
            <p className="text-muted-foreground">No tracks in this playlist yet.</p>
            <p className="mt-2 text-sm text-muted-foreground">
              Add tracks from your library to get started.
            </p>
          </div>
        )}
        {allTracks.length > 0 && (
          <PlaylistTracksList
            playlistId={playlistId}
            tracks={allTracks}
            totalTracks={rowCount ?? allTracks.length}
            canEdit={can_edit}
            hasNextPage={hasNextPage}
            isFetchingNextPage={isFetchingNextPage}
            fetchNextPage={fetchNextPage}
            loadMoreError={
              isFetchNextPageError
                ? apiErrorMessage(tracksError, "Couldn’t load more tracks.")
                : null
            }
            dropOrder={dropOrder}
            keepRowFocus={keepRowFocus}
            onPlayTrack={playFromRow}
            onRemoveTrack={removeTrack}
            onReorderTracks={reorderTracks}
          />
        )}
      </section>
      <MusicDetailBackNav tab="playlists" label="Back to Playlists" className="mt-8" />
    </article>
  );
}

type PlaylistTracksListProps = {
  playlistId: number;
  tracks: PlaylistTrackType[];
  totalTracks: number;
  canEdit: boolean;
  hasNextPage: boolean;
  isFetchingNextPage: boolean;
  fetchNextPage: FetchNextPage;
  loadMoreError: string | null;
  dropOrder: number[] | null;
  keepRowFocus: ReturnType<typeof rowFocusKeeper>;
  /** Called with the rows as listed, which a pending reorder has moved. */
  onPlayTrack: (listed: PlaylistTrackType[], track: PlaylistTrackType) => void;
  onRemoveTrack: (trackId: number) => void;
  onReorderTracks: (trackIds: number[]) => void;
};

const DRAGGABLE_TRACK_LIMIT = 200;

const focusTracksHeading = () =>
  document.getElementById("tracks-heading")?.focus({ preventScroll: true });

const keepFocusOffBody = handFocusOn(focusTracksHeading);

// An open menu is outside its row and closes with it.
const focusedRowControl = () => {
  const focused = document.activeElement;
  const triggerId = focused?.closest('[role="menu"]')?.getAttribute("aria-labelledby");
  return triggerId ? document.getElementById(triggerId) : focused;
};

/**
 * A row's ref: a removal, here or elsewhere, or a deleted file takes the row
 * away. The cleanup runs while it is still in the page. Its open menu holds
 * focus until both are gone, and a menu that has just closed has yet to give
 * it back. The virtual list also lets go of rows whose track is still `listed`,
 * and a reader who leaves the page takes every row away.
 */
const rowFocusHandOver =
  (listed?: { current: ReadonlyMap<number, unknown> }) => (row: HTMLElement | null) => () => {
    const inRow =
      document.activeElement === document.body
        ? row?.querySelector("[data-focus-returning]") != null
        : row?.contains(focusedRowControl());
    if (!row || !inRow) return;
    const heading = document.getElementById("tracks-heading");
    queueMicrotask(() => {
      if (document.activeElement !== document.body || !heading?.isConnected) return;
      if (!listed?.current.has(Number(row.dataset.trackId))) focusTracksHeading();
    });
  };

const keepRowFocusOffBody = rowFocusHandOver();

// Reversed: a sortable row has a drag handle before the controls both lists have.
const rowControls = (row: Element) => [...row.querySelectorAll("button")].reverse();

/**
 * A ref for the two lists that take turns, which replaces every row, and for
 * the empty state: the same control of the same track takes focus again, or the
 * heading where there is no such row (yet). The cleanup runs while the old rows
 * are still there.
 */
function rowFocusKeeper() {
  let kept: { trackId: string; control: number } | null = null;

  return (list: HTMLDivElement) => {
    if (kept) {
      const row = list.querySelector(`[data-track-id="${kept.trackId}"]`);
      const control = row && rowControls(row)[kept.control];
      if (control) control.focus({ preventScroll: true });
      else focusTracksHeading();
      kept = null;
    }

    return () => {
      const control = focusedRowControl();
      const row = control?.closest<HTMLElement>("[data-track-id]");
      if (!row?.dataset.trackId) return;
      kept = {
        trackId: row.dataset.trackId,
        control: rowControls(row).findIndex((button) => button === control),
      };
    };
  };
}

function PlaylistTracksList({
  playlistId,
  tracks,
  totalTracks,
  canEdit,
  hasNextPage,
  isFetchingNextPage,
  fetchNextPage,
  loadMoreError,
  dropOrder,
  keepRowFocus,
  onPlayTrack,
  onRemoveTrack,
  onReorderTracks,
}: PlaylistTracksListProps) {
  // A removal landing meanwhile falls back to the server's list.
  const trackMap = new Map(tracks.map((track) => [track.id, track]));
  const orderedTracks =
    dropOrder !== null && dropOrder.length === tracks.length &&
    dropOrder.every((trackId) => trackMap.has(trackId))
      ? dropOrder.map((trackId) => trackMap.get(trackId))
          .filter((track): track is PlaylistTrackType => track !== undefined)
      : tracks;

  const handlePlayTrack = (track: PlaylistTrackType) => {
    onPlayTrack(orderedTracks, track);
  };

  const useDraggableList = canEdit && orderedTracks.length <= DRAGGABLE_TRACK_LIMIT && !hasNextPage;

  // The last page landing swaps the lists under a reader who may be deep in
  // them. Deferred, the swap is a transition: the virtual list they have stays
  // up until the draggable chunk has loaded, where the spinner collapsed the
  // page and threw the scroll back to the top. A playlist that opens draggable
  // still shows the spinner. Only the switch to dragging waits: a list that
  // stops being whole must stop taking drops at once.
  const showDraggableList = useDeferredValue(useDraggableList) && useDraggableList;

  // Keyed: a refresh takes a failed page's message away, not the footer.
  const footer = (
    <div key={loadMoreError === null ? "loading" : "failed"} ref={keepFocusOffBody}>
      <InfiniteListFooter
        isFetchingNextPage={isFetchingNextPage}
        loadMoreError={loadMoreError}
        onRetry={() => void fetchNextPage()}
      />
    </div>
  );
  return (
    <Suspense
      fallback={
        <div className="flex justify-center rounded-xl border border-primary/10 bg-muted/30 py-12">
          <Spinner size="xl" tone="primary" />
        </div>
      }
    >
      <div key={showDraggableList ? "sortable" : "virtual"} ref={keepRowFocus}>
        {showDraggableList ? (
          <>
            <DraggableTrackList
              tracks={orderedTracks}
              canEdit={canEdit}
              onReorder={onReorderTracks}
              onPlayTrack={handlePlayTrack}
              onRemoveTrack={onRemoveTrack}
              rowRef={keepRowFocusOffBody}
            />
            {footer}
          </>
        ) : (
          <VirtualizedPlaylistTracksList
            playlistId={playlistId}
            tracks={orderedTracks}
            totalTracks={totalTracks}
            canEdit={canEdit}
            hasNextPage={hasNextPage}
            isFetchingNextPage={isFetchingNextPage}
            fetchNextPage={fetchNextPage}
            footer={footer}
            onPlayTrack={handlePlayTrack}
            onRemoveTrack={onRemoveTrack}
          />
        )}
      </div>
    </Suspense>
  );
}

type VirtualizedPlaylistTracksListProps = {
  tracks: PlaylistTrackType[];
  totalTracks: number;
  playlistId: number;
  canEdit: boolean;
  hasNextPage: boolean;
  isFetchingNextPage: boolean;
  fetchNextPage: FetchNextPage;
  footer: ReactNode;
  onPlayTrack: (track: PlaylistTrackType) => void;
  onRemoveTrack: (trackId: number) => void;
};

function VirtualizedPlaylistTracksList({
  tracks,
  totalTracks,
  playlistId,
  canEdit,
  hasNextPage,
  isFetchingNextPage,
  fetchNextPage,
  footer,
  onPlayTrack,
  onRemoveTrack,
}: VirtualizedPlaylistTracksListProps) {
  const matchTrackPlayback = useTrackPlaybackMatcher();

  // Keyed by track: an edit made elsewhere can move the rows under an open menu.
  // A list that is not whole yet can repeat a track.
  const lastRowOf = new Map(tracks.map((track, index) => [track.id, index]));

  // A row that has gone asks for the list as it is by then; its own ref is
  // from the render before.
  const listed = useRef(lastRowOf);
  useLayoutEffect(() => {
    listed.current = lastRowOf;
  });
  const keepRemovedRowFocusOffBody = rowFocusHandOver(listed);

  const onChange = useVirtualizedInfiniteLoader({
    itemCount: tracks.length,
    hasNextPage,
    isFetchingNextPage,
    fetchNextPage,
    scopeKey: playlistId,
  });
  return (
    <VirtualTrackList
      className={DETAIL_TRACK_LIST_CONTAINER_CLASS}
      label="Playlist tracks"
      count={tracks.length}
      setSize={totalTracks}
      getItemKey={(index) =>
        lastRowOf.get(tracks[index].id) === index ? tracks[index].id : `repeat-${index}`
      }
      onChange={onChange}
      renderRow={(index) => {
        const track = tracks[index];
        return (
          <TrackItem
            ref={keepRemovedRowFocusOffBody}
            {...trackRowProps(track)}
            variant="playlist"
            {...matchTrackPlayback(track.id)}
            onPlay={() => onPlayTrack(track)}
            showActionsMenu
            canRemoveFromPlaylist={canEdit}
            onRemoveFromPlaylist={() => onRemoveTrack(track.id)}
          />
        );
      }}
      footer={footer}
    />
  );
}
