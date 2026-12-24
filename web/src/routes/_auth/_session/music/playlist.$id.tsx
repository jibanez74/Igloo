import {
  lazy,
  Suspense,
  useDeferredValue,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type RefObject,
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
import { cn } from "@/lib/utils";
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
  const { data, isPending, isError, refetch } = useQuery(playlistDetailsQueryOpts(playlistId ?? 0));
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
      {(loaded, id) => <PlaylistContent key={id} playlistId={id} data={loaded} />}
    </MediaDetailGuard>
  );
}

type PlaylistContentProps = { playlistId: number; data: PlaylistDetailResponseType };

function PlaylistContent({ playlistId, data }: PlaylistContentProps) {
  const queryClient = useQueryClient();
  const audioPlayer = useAudioPlayerActions();
  const [isLoadingRest, setIsLoadingRest] = useState(false);

  const { playlist, track_count, duration, is_owner, can_edit, owner, artwork } = data;
  const coverUrl = getMediaImageUrl(unwrapString(playlist.cover_image));
  const artUrls = playlistArtUrls(
    coverUrl ?? "",
    artwork.map(cover => getMediaImageUrl(cover) ?? "").filter(url => url !== ""),
  );
  const description = unwrapString(playlist.description);

  const {
    data: tracksData,
    error: tracksError,
    fetchNextPage,
    hasNextPage,
    isError: tracksFailed,
    isFetchingNextPage,
    isFetchNextPageError,
    isLoading: isLoadingTracks,
    isRefetchError: tracksRefreshFailed,
    isRefetching: isRefreshingTracks,
    refetch: refetchTracks,
  } = useInfiniteQuery(playlistTracksInfiniteQueryOpts(playlistId));

  // The server refuses a reorder that repeats a track. Only a whole list can be
  // reordered; until then the loader needs each page's rows.
  const loadedTracks = tracksData?.pages.flatMap((page) => page.tracks) ?? [];
  const allTracks = hasNextPage ? loadedTracks : dedupeById(loadedTracks);
  // A failed later page keeps the pages shown and offers its own retry.
  const tracksLoadFailed = tracksFailed && tracksData === undefined;
  const tracksHeadingRef = useRef<HTMLHeadingElement | null>(null);

  const retryTracksRefresh = () => {
    // The button goes away while the retry runs.
    tracksHeadingRef.current?.focus({ preventScroll: true });
    void refetchTracks();
  };

  // The header and the rows are read apart, and an edit made elsewhere can show
  // in one of them first: read the older one again. A track deleted from the
  // library only lowers the count.
  const rowsUpdatedAt = tracksData?.pages.at(-1)?.updated_at;
  const rowsTotal = tracksData?.pages.at(-1)?.total;
  useEffect(() => {
    if (rowsUpdatedAt === undefined || rowsTotal === undefined) return;
    const sameEdit = rowsUpdatedAt === playlist.updated_at;
    if (sameEdit && rowsTotal === track_count) return;

    const rowsAreOlder = sameEdit
      ? rowsTotal > track_count
      : rowsUpdatedAt < playlist.updated_at;
    const { queryKey } = rowsAreOlder
      ? playlistTracksInfiniteQueryOpts(playlistId)
      : playlistDetailsQueryOpts(playlistId);
    void queryClient.refetchQueries({ queryKey }, { cancelRefetch: false });
  }, [queryClient, playlistId, rowsUpdatedAt, rowsTotal, playlist.updated_at, track_count]);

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
      // An edit during the drain changes it from the rendered track_count.
      total: pages.at(-1)?.total ?? track_count,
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
      showActionFailed(action, "This playlist has no tracks to play yet.");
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
              <span>{pluralize(track_count, "track")}</span>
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
          {track_count > 0 && (
            <div className={MUSIC_DETAIL_ACTIONS_CLASS}>
              <PlayShuffleButtons
                playLabel="Play All"
                playAriaLabel={`Play all ${pluralize(track_count, "track")}`}
                shuffleAriaLabel={`Shuffle all ${pluralize(track_count, "track")}`}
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
          ref={tracksHeadingRef}
          id="tracks-heading"
          tabIndex={-1}
          className={cn(DETAIL_RAIL_HEADING_CLASS, "flex items-center gap-2")}
        >
          <List className="size-5 text-primary" aria-hidden="true" />
          Tracks
        </h2>
        {isLoadingTracks && (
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
        {tracksRefreshFailed && isRefreshingTracks && (
          <div className="flex justify-center py-4">
            <Spinner size="lg" tone="primary" />
          </div>
        )}
        {tracksRefreshFailed && !isRefreshingTracks && (
          <div className="mb-4">
            <LoadErrorAlert
              message={apiErrorMessage(tracksError, "Couldn’t refresh this playlist’s tracks.")}
              onRetry={retryTracksRefresh}
            />
          </div>
        )}
        {tracksData !== undefined && allTracks.length === 0 && (
          <div className="rounded-xl border border-primary/10 bg-muted/30 py-12 text-center">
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
            totalTracks={track_count}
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
  /** Called with the rows as listed, which a pending reorder has moved. */
  onPlayTrack: (listed: PlaylistTrackType[], track: PlaylistTrackType) => void;
  onRemoveTrack: (trackId: number) => void;
  onReorderTracks: (trackIds: number[]) => void;
};

const DRAGGABLE_TRACK_LIMIT = 200;

// Counted from the row's end: a sortable row has a drag handle before the rest.
type RowControl = { trackId: string; fromEnd: number };

const rowControls = (row: Element) => [...row.querySelectorAll("button")].reverse();

function focusedRowControl(): RowControl | null {
  const focused = document.activeElement;
  // An open menu is outside its row and closes with it.
  const triggerId = focused?.closest('[role="menu"]')?.getAttribute("aria-labelledby");
  const control = triggerId ? document.getElementById(triggerId) : focused;
  const row = control?.closest<HTMLElement>("[data-track-id]");
  if (!row?.dataset.trackId) return null;
  return {
    trackId: row.dataset.trackId,
    fromEnd: rowControls(row).findIndex((button) => button === control),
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

  // The swap replaces every row, the focused control's too.
  const listRef = useRef<HTMLDivElement | null>(null);
  const focusedControlRef = useRef<RowControl | null>(null);
  useLayoutEffect(() => {
    const focused = focusedControlRef.current;
    focusedControlRef.current = null;
    if (!showDraggableList || !focused) return;
    const row = listRef.current?.querySelector(`[data-track-id="${focused.trackId}"]`);
    if (row) rowControls(row)[focused.fromEnd]?.focus({ preventScroll: true });
  }, [showDraggableList]);
  return (
    <div ref={listRef}>
      <Suspense
        fallback={
          <div className="flex justify-center rounded-xl border border-primary/10 bg-muted/30 py-12">
            <Spinner size="xl" tone="primary" />
          </div>
        }
      >
        {showDraggableList ? (
          <>
            <DraggableTrackList
              tracks={orderedTracks}
              canEdit={canEdit}
              onReorder={onReorderTracks}
              onPlayTrack={handlePlayTrack}
              onRemoveTrack={onRemoveTrack}
            />
            <InfiniteListFooter
              isFetchingNextPage={isFetchingNextPage}
              loadMoreError={loadMoreError}
              onRetry={() => void fetchNextPage()}
            />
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
            loadMoreError={loadMoreError}
            onPlayTrack={handlePlayTrack}
            onRemoveTrack={onRemoveTrack}
            focusedControlRef={focusedControlRef}
          />
        )}
      </Suspense>
    </div>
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
  loadMoreError: string | null;
  onPlayTrack: (track: PlaylistTrackType) => void;
  onRemoveTrack: (trackId: number) => void;
  /** Where the control that has focus when the list goes away is kept. */
  focusedControlRef: RefObject<RowControl | null>;
};

function VirtualizedPlaylistTracksList({
  tracks,
  totalTracks,
  playlistId,
  canEdit,
  hasNextPage,
  isFetchingNextPage,
  fetchNextPage,
  loadMoreError,
  onPlayTrack,
  onRemoveTrack,
  focusedControlRef,
}: VirtualizedPlaylistTracksListProps) {
  const matchTrackPlayback = useTrackPlaybackMatcher();

  // Keyed by track: an edit made elsewhere can move the rows under an open menu.
  // A list that is not whole yet can repeat a track.
  const lastRowOf = new Map(tracks.map((track, index) => [track.id, index]));

  // A layout cleanup runs while the rows are still in the page.
  useLayoutEffect(
    () => () => {
      focusedControlRef.current = focusedRowControl();
    },
    [focusedControlRef],
  );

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
      // A removal can land before track_count catches up.
      setSize={Math.max(totalTracks, tracks.length)}
      getItemKey={(index) =>
        lastRowOf.get(tracks[index].id) === index ? tracks[index].id : `repeat-${index}`
      }
      onChange={onChange}
      renderRow={(index) => {
        const track = tracks[index];
        return (
          <TrackItem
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
      footer={
        <InfiniteListFooter
          isFetchingNextPage={isFetchingNextPage}
          loadMoreError={loadMoreError}
          onRetry={() => void fetchNextPage()}
        />
      }
    />
  );
}
