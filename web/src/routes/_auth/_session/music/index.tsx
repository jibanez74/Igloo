import { Skeleton } from "@/components/ui/skeleton";
import { memo, useEffect, useRef, useState, type CSSProperties } from "react";
import { createFileRoute, stripSearchParams } from "@tanstack/react-router";
import { noop, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Disc3, Heart, List, ListMusic, Music, Play, Shuffle, User, Users } from "lucide-react";
import { Spinner } from "@/components/ui/spinner";
import { useContentFadeTransition } from "@/hooks/useContentFadeTransition";
import {
  useVirtualizedInfiniteLoader,
  type FetchNextPage,
} from "@/hooks/useVirtualizedInfiniteLoader";
import { showActionFailed } from "@/lib/toast-helpers";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import InfiniteListFooter from "@/components/shared/InfiniteListFooter";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import RefreshErrorAlert from "@/components/shared/RefreshErrorAlert";
import { apiErrorMessage } from "@/lib/is-api-failure";
import { pluralize } from "@/lib/format";
import { trackRowProps } from "@/lib/track-row-props";
import {
  albumsPaginatedQueryOpts,
  likedTracksQueryOpts,
  musiciansPaginatedQueryOpts,
  musicStatsQueryOpts,
  playlistsQueryOpts,
  albumSearchStatusQueryOpts,
  spotifyStatusQueryOpts,
  tracksInfiniteQueryOpts,
  warmLikedTrackIds,
} from "@/lib/query-opts";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { useTrackPlaybackMatcher } from "@/hooks/useTrackPlaybackMatcher";
import {
  ALBUMS_PER_PAGE,
  LIKED_TRACKS_PER_PAGE,
  MUSICIAN_CARD_GRID_CLASS,
  MUSICIANS_PER_PAGE,
  TRACK_LIST_CONTAINER_CLASS,
  VIRTUAL_LIST_LETTER_HEIGHT,
  VIRTUAL_LIST_TRACK_HEIGHT,
  LIBRARY_NOUNS,
  MUSIC_INDEX_DEFAULT_SEARCH,
} from "@/lib/constants";

import AlbumCard, { AlbumCardSkeleton } from "@/components/music/AlbumCard";
import MusicianCard, { MusicianCardSkeleton } from "@/components/music/MusicianCard";
import LibraryAllTab from "@/components/shared/LibraryAllTab";
import LibraryMoreMenu, {
  RequestMediaMenuItem,
  RefreshLibraryMenuItem,
} from "@/components/shared/LibraryMoreMenu";
import LibraryPlaylistsTab, {
  LikedViewBreadcrumb,
  type LikedViewBack,
} from "@/components/shared/LibraryPlaylistsTab";
import LibraryStats from "@/components/shared/LibraryStats";
import LibraryTabs, { type LibraryTab } from "@/components/shared/LibraryTabs";
import TrackItem from "@/components/music/TrackItem";
import VirtualTrackList from "@/components/music/VirtualTrackList";
import LibraryEmptyState from "@/components/shared/LibraryEmptyState";
import { Button } from "@/components/ui/button";
import RequestAlbumDialog from "@/components/music/RequestAlbumDialog";
import RequestTrackDialog from "@/components/music/RequestTrackDialog";
import type { TrackListItemType, VirtualItem } from "@/types/music";
import { musicSearchSchema, searchPatcher, type MusicSearchParams } from "@/lib/route-search";
import { pagedTitle, routeHead } from "@/lib/route-head";
import { handFocusOn } from "@/lib/utils";
import { loadOnEntry, loadStatic } from "@/lib/route-loads";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import PageHeader from "@/components/shared/PageHeader";

const MUSIC_DESCRIPTION =
  "Browse your collection of musicians, albums, tracks, and playlists in your Igloo media library.";

function musicTitle(search: MusicSearchParams) {
  switch (search.tab) {
    case "musicians":
      return pagedTitle("Musicians", search.musiciansPage);
    case "tracks":
      return "Tracks";
    case "playlists":
      return search.playlistsView === "liked"
        ? pagedTitle("Liked Tracks", search.likedTracksPage)
        : "Music Playlists";
    case "albums":
      return pagedTitle("Music Library", search.albumsPage);
  }
}

export const Route = createFileRoute("/_auth/_session/music/")({
  validateSearch: musicSearchSchema,
  search: { middlewares: [stripSearchParams(MUSIC_INDEX_DEFAULT_SEARCH)] },
  loaderDeps: ({ search: { tab, albumsPage, musiciansPage, playlistsView, likedTracksPage } }) => ({
    tab,
    albumsPage,
    musiciansPage,
    playlistsView,
    likedTracksPage,
  }),
  loader: async ({ context, cause, deps }) => {
    const { queryClient } = context;
    const loads: Promise<unknown>[] = [loadStatic(queryClient, musicStatsQueryOpts())];

    switch (deps.tab) {
      case "albums":
        loads.push(
          loadStatic(queryClient, albumsPaginatedQueryOpts(deps.albumsPage, ALBUMS_PER_PAGE)),
        );
        break;
      case "musicians":
        loads.push(
          loadStatic(queryClient, musiciansPaginatedQueryOpts(deps.musiciansPage, MUSICIANS_PER_PAGE)),
        );
        break;
      case "tracks":
        // Its pages throw and retry, so the loader does not wait: a failure
        // never reaches the route's boundary.
        void queryClient.infiniteQuery(tracksInfiniteQueryOpts()).catch(noop);
        warmLikedTrackIds(queryClient);
        break;
      case "playlists":
        if (deps.playlistsView === "liked") warmLikedTrackIds(queryClient);
        loads.push(
          deps.playlistsView === "liked"
            ? loadStatic(queryClient, likedTracksQueryOpts(deps.likedTracksPage))
            : loadStatic(queryClient, playlistsQueryOpts()),
        );
        break;
    }

    await loadOnEntry(cause, loads);
  },
  head: ({ match }) => routeHead(musicTitle(match.search), MUSIC_DESCRIPTION),
  component: MusicPage,
});

const MUSIC_TABS: readonly LibraryTab<MusicSearchParams["tab"]>[] = [
  { value: "musicians", label: "Musicians", icon: Users },
  { value: "albums", label: "Albums", icon: Disc3 },
  { value: "tracks", label: "Tracks", icon: List },
  { value: "playlists", label: "Playlists", icon: ListMusic },
];

function MusicPage() {
  const { tab, albumsPage, musiciansPage, playlistsView } = Route.useSearch();
  const patchSearch = searchPatcher(Route.useNavigate(), "/music");
  const fade = useContentFadeTransition();

  let content = (
    <LibraryAllTab
      heading="All albums"
      queryOpts={albumsPaginatedQueryOpts(albumsPage, ALBUMS_PER_PAGE)}
      getItems={data => data.albums}
      renderCard={album => <AlbumCard album={album} />}
      currentPage={albumsPage}
      perPage={ALBUMS_PER_PAGE}
      noun={LIBRARY_NOUNS.album}
      emptyIcon={Disc3}
      skeletonCard={<AlbumCardSkeleton />}
      onPageChange={page => patchSearch({ albumsPage: page })}
    />
  );

  if (tab === "musicians") {
    content = (
      <LibraryAllTab
        heading="All musicians"
        queryOpts={musiciansPaginatedQueryOpts(musiciansPage, MUSICIANS_PER_PAGE)}
        getItems={data => data.musicians}
        renderCard={musician => <MusicianCard musician={musician} />}
        currentPage={musiciansPage}
        perPage={MUSICIANS_PER_PAGE}
        noun={LIBRARY_NOUNS.musician}
        emptyIcon={Users}
        gridClassName={MUSICIAN_CARD_GRID_CLASS}
        skeletonCard={<MusicianCardSkeleton />}
        onPageChange={page => patchSearch({ musiciansPage: page })}
      />
    );
  }

  if (tab === "tracks") {
    content = <TracksTabContent />;
  }

  if (tab === "playlists") {
    content = (
      <LibraryPlaylistsTab
        kind="music"
        queryOpts={playlistsQueryOpts()}
        liked={playlistsView === "liked"}
        onLikedChange={liked =>
          patchSearch({ playlistsView: liked ? "liked" : "playlists", likedTracksPage: 1 })
        }
        likedLabel="Liked tracks"
        likedAriaLabel="View liked tracks"
        createAriaLabel="Create new playlist"
        emptyIcon={ListMusic}
        emptyMessage="No playlists yet. Use New playlist to group tracks."
        announceCount
        likedView={LikedTracks}
      />
    );
  }
  return (
    <div className="@container min-w-0">
      <PageHeader
        icon={Music}
        title="Music Library"
        meta={
          <LibraryStats
            queryOpts={musicStatsQueryOpts()}
            figures={[
              {
                icon: Disc3,
                label: "Albums",
                noun: LIBRARY_NOUNS.album,
                getValue: data => data.total_albums,
              },
              {
                icon: Music,
                label: "Tracks",
                noun: LIBRARY_NOUNS.track,
                getValue: data => data.total_tracks,
              },
              {
                icon: User,
                label: "Musicians",
                noun: LIBRARY_NOUNS.musician,
                getValue: data => data.total_musicians,
              },
            ]}
          />
        }
        actions={<MoreMenu />}
      />
      <LibraryTabs
        tabs={MUSIC_TABS}
        value={tab}
        onChange={next => patchSearch({ tab: next })}
        fade={fade}
        listClassName="grid-cols-2 sm:grid-cols-4"
      >
        {content}
      </LibraryTabs>
    </div>
  );
}

function MoreMenu() {
  const moreOptionsButtonRef = useRef<HTMLButtonElement | null>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const [requestAlbumOpen, setRequestAlbumOpen] = useState(false);
  const [requestTrackOpen, setRequestTrackOpen] = useState(false);
  const { data: spotifyStatusData, isPending: spotifyStatusPending } = useQuery(
    spotifyStatusQueryOpts(),
  );
  const { data: albumSearchStatusData, isPending: albumSearchStatusPending } =
    useQuery(albumSearchStatusQueryOpts());

  const spotifyAvailable =
    spotifyStatusData?.error === false ? spotifyStatusData.data.available : false;
  const albumSearchAvailable =
    albumSearchStatusData?.error === false ? albumSearchStatusData.data.available : false;
  return (
    <>
      <LibraryMoreMenu open={menuOpen} onOpenChange={setMenuOpen} triggerRef={moreOptionsButtonRef}>
        <RefreshLibraryMenuItem
          library="music"
          menuOpen={menuOpen}
          onSettled={() => setMenuOpen(false)}
        />
        <RequestMediaMenuItem
          label="Request Album"
          provider="Album"
          available={albumSearchAvailable}
          statusLoading={albumSearchStatusPending}
          onSelect={() => setRequestAlbumOpen(true)}
        />
        <RequestMediaMenuItem
          label="Request Track"
          provider="Spotify"
          available={spotifyAvailable}
          statusLoading={spotifyStatusPending}
          onSelect={() => setRequestTrackOpen(true)}
        />
      </LibraryMoreMenu>
      {requestAlbumOpen && (
        <RequestAlbumDialog
          open={requestAlbumOpen}
          onOpenChange={setRequestAlbumOpen}
          restoreFocusRef={moreOptionsButtonRef}
        />
      )}
      {requestTrackOpen && (
        <RequestTrackDialog
          open={requestTrackOpen}
          onOpenChange={setRequestTrackOpen}
          restoreFocusRef={moreOptionsButtonRef}
        />
      )}
    </>
  );
}

// The height of a real track row, so nothing shifts (CLS).
function TrackRowSkeleton() {
  return (
    <div
      className="flex h-(--row-height) items-center gap-2 p-3 sm:gap-4 sm:px-4"
      style={{ "--row-height": `${VIRTUAL_LIST_TRACK_HEIGHT}px` } as CSSProperties}
    >
      <Skeleton pulse className="size-9 shrink-0 rounded-full" />
      <div className="min-w-0 flex-1">
        <Skeleton pulse className="h-4 w-1/2" />
        <Skeleton pulse className="mt-2 h-3 w-1/3" />
      </div>
      <Skeleton pulse className="h-3 w-10 shrink-0" />
    </div>
  );
}

function TracksListSkeleton() {
  return (
    <SkeletonStatus label="Loading tracks">
      <div className={TRACK_LIST_CONTAINER_CLASS}>
        {Array.from({ length: 8 }).map((_, i) => <TrackRowSkeleton key={i} />)}
      </div>
    </SkeletonStatus>
  );
}

// The tab panel is a tab stop named by its tab.
const keepFocusInPanel = handFocusOn((leaving) =>
  leaving.closest<HTMLElement>('[role="tabpanel"]')?.focus({ preventScroll: true }),
);

function TracksTabContent() {
  const {
    data,
    error,
    fetchNextPage,
    fetchStatus,
    hasNextPage,
    isError,
    isFetchingNextPage,
    isFetchNextPageError,
    isPending,
    isRefetchError,
    refetch,
  } = useInfiniteQuery(tracksInfiniteQueryOpts());

  const pages = data?.pages ?? [];

  const allTracks = pages.flatMap(page => page.tracks);

  // The newest page's count, since a scan may run while the list loads. Never
  // below the rows on screen, which a library that shrank meanwhile still
  // lists. At the end the rows count themselves: tracks added above the last
  // page are not among them until the list is read again.
  const totalTracks = hasNextPage
    ? Math.max(pages.at(-1)?.total ?? 0, allTracks.length)
    : allTracks.length;

  const virtualItems = flattenToVirtualItems(allTracks);

  const getAnnouncement = () => {
    if (isPending) return undefined;
    if (allTracks.length === 0) return "No tracks found";
    if (isFetchingNextPage) return undefined;
    return `${allTracks.length} of ${totalTracks} tracks loaded`;
  };

  if (isPending) {
    return <TracksListSkeleton />;
  }

  // A failed later page keeps the pages shown and offers its own retry.
  if (isError && !data) {
    return (
      <LoadErrorAlert
        message={apiErrorMessage(error, "Couldn’t load tracks.")}
        onRetry={() => void refetch()}
      />
    );
  }

  const refreshError = (
    <RefreshErrorAlert
      ref={keepFocusInPanel}
      isRefetchError={isRefetchError}
      fetchStatus={fetchStatus}
      error={error}
      fallback="Couldn’t refresh tracks."
      onRetry={() => void refetch()}
    />
  );

  if (allTracks.length === 0) {
    return (
      <div>
        <LiveAnnouncer message={getAnnouncement()} />
        {refreshError}
        <LibraryEmptyState icon={Music} message="No tracks found in your library." />
      </div>
    );
  }
  return (
    <div>
      <LiveAnnouncer message={getAnnouncement()} />
      {refreshError}
      <div className="mb-4 flex justify-end">
        <div className="flex flex-wrap justify-end gap-2">
          <LibraryStartButton kind="play" />
          <LibraryStartButton kind="shuffle" />
        </div>
      </div>
      <VirtualizedTracksList
        virtualItems={virtualItems}
        allTracks={allTracks}
        totalTracks={totalTracks}
        nextCursor={pages.at(-1)?.next_cursor}
        hasNextPage={hasNextPage}
        isFetchingNextPage={isFetchingNextPage}
        fetchNextPage={fetchNextPage}
        loadMoreError={
          isFetchNextPageError ? apiErrorMessage(error, "Couldn’t load more tracks.") : null
        }
      />
    </div>
  );
}

// The pages of the library's track list loaded so far, and where they end.
type LoadedLibrary = { tracks: TrackListItemType[]; cursor: string | undefined };

type VirtualizedTracksListProps = {
  virtualItems: VirtualItem[];
  allTracks: TrackListItemType[];
  totalTracks: number;
  nextCursor: string | undefined;
  hasNextPage: boolean;
  isFetchingNextPage: boolean;
  fetchNextPage: FetchNextPage;
  loadMoreError: string | null;
};

function VirtualizedTracksList({
  virtualItems,
  allTracks,
  totalTracks,
  nextCursor,
  hasNextPage,
  isFetchingNextPage,
  fetchNextPage,
  loadMoreError,
}: VirtualizedTracksListProps) {
  // Rows are memoized, so they read the list through a stable ref.
  const libraryRef = useRef<LoadedLibrary>({ tracks: allTracks, cursor: nextCursor });
  useEffect(() => {
    libraryRef.current = { tracks: allTracks, cursor: nextCursor };
  });

  const onChange = useVirtualizedInfiniteLoader({
    itemCount: virtualItems.length,
    hasNextPage,
    isFetchingNextPage,
    fetchNextPage,
    scopeKey: "music-tracks",
  });
  return (
    <VirtualTrackList
      className={TRACK_LIST_CONTAINER_CLASS}
      label="Tracks"
      count={virtualItems.length}
      setSize={totalTracks}
      estimateSize={(index) =>
        virtualItems[index]?.type === "letter"
          ? VIRTUAL_LIST_LETTER_HEIGHT
          : VIRTUAL_LIST_TRACK_HEIGHT
      }
      // The letter headers sit between the tracks, outside the count.
      positionOf={(index) => {
        const item = virtualItems[index];
        return item?.type === "track" ? item.trackIndex : null;
      }}
      onChange={onChange}
      renderRow={(index) => {
        const item = virtualItems[index];
        if (!item) return null;
        if (item.type === "letter") return <LetterHeader letter={item.letter} />;
        return (
          <>
            {item.sectionLetter !== undefined && (
              <span className="sr-only">{sectionCueLabel(item.sectionLetter)}</span>
            )}
            <TrackListItem track={item.track} libraryRef={libraryRef} />
          </>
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

const LIBRARY_STARTS = {
  play: {
    start: "startPlayAllPlayback",
    variant: "outline",
    label: "Play all",
    action: "start playback",
    log: "Failed to start playback:",
    icon: <Play className="size-4 fill-current" aria-hidden="true" />,
  },
  shuffle: {
    start: "startShufflePlayback",
    variant: "accent",
    label: "Shuffle all",
    action: "start shuffle",
    log: "Failed to start shuffle playback:",
    icon: <Shuffle className="size-4" aria-hidden="true" />,
  },
} as const;

// Not `disabled`: a disabled media control leaves iOS VoiceOver's focus
// order (§1.7).
function LibraryStartButton({ kind }: { kind: keyof typeof LIBRARY_STARTS }) {
  const [isLoading, setIsLoading] = useState(false);
  const audioPlayer = useAudioPlayerActions();
  const { start, variant, label, action, log, icon } = LIBRARY_STARTS[kind];

  const handleStart = async () => {
    if (isLoading) return;
    setIsLoading(true);

    try {
      await audioPlayer[start]();
    } catch (error) {
      console.error(log, error);
      showActionFailed(action);
    }

    setIsLoading(false);
  };
  return (
    <Button
      variant={variant}
      shape="pill"
      onClick={handleStart}
      aria-disabled={isLoading}
      className="min-h-10 aria-disabled:opacity-50"
      aria-label={`${label} tracks`}
    >
      {isLoading ? <Spinner /> : icon}
      <span>{label}</span>
    </Button>
  );
}

// Presentational: the list role allows only list items as children. The
// first row of the letter announces the section instead (§3.2).
function LetterHeader({ letter }: { letter: string }) {
  return (
    <div
      role="presentation"
      aria-hidden="true"
      className="border-b border-primary/20 bg-muted/50 px-4 py-3 text-2xl font-bold text-primary"
    >
      {letter}
    </div>
  );
}

// Memoized because the parent VirtualizedTracksList opts out of the React
// Compiler ("use no memo") and re-renders on every scroll tick; without memo,
// each windowed row re-renders each frame even though `track` has stable
// identity from the cached query pages. The compiler can't cover this: it only
// memoizes within a component, and the opted-out parent hands fresh row JSX
// each render, so this memo is required.
// react-doctor-disable-next-line react-doctor/react-compiler-no-manual-memoization
const TrackListItem = memo(function TrackListItem({
  track,
  libraryRef,
}: { track: TrackListItemType; libraryRef: React.RefObject<LoadedLibrary> }) {
  const audioPlayer = useAudioPlayerActions();
  const matchTrackPlayback = useTrackPlaybackMatcher();

  // The loaded pages are the head of what Play all walks, so the queue goes on
  // past them instead of ending where the list stopped loading.
  const handlePlay = () => {
    const { tracks, cursor } = libraryRef.current;
    audioPlayer.playTracks(tracks, { startTrackId: track.id, libraryCursor: cursor });
  };
  return (
    <TrackItem
      {...trackRowProps(track)}
      variant="library"
      {...matchTrackPlayback(track.id)}
      onPlay={handlePlay}
      showActionsMenu
    />
  );
});

function sectionCueLabel(letter: string): string {
  return letter === "#" ? "Other titles section" : `${letter} section`;
}

function flattenToVirtualItems(tracks: TrackListItemType[]): VirtualItem[] {
  const items: VirtualItem[] = [];
  let currentLetter: string | null = null;

  tracks.forEach((track, index) => {
    const firstChar = track.title.charAt(0).toUpperCase();
    const letter = /[A-Z]/.test(firstChar) ? firstChar : "#";

    const startsSection = letter !== currentLetter;
    if (startsSection) {
      items.push({ type: "letter", letter });
      currentLetter = letter;
    }

    items.push({
      type: "track",
      track,
      trackIndex: index + 1,
      sectionLetter: startsSection ? letter : undefined,
    });
  });
  return items;
}

const LIKED_TRACK_NOUN = { singular: "liked track", plural: "liked tracks" };

function LikedTracks({ back }: { back: LikedViewBack }) {
  const { likedTracksPage: page } = Route.useSearch();
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const patchSearch = searchPatcher(Route.useNavigate(), "/music");
  const audioPlayer = useAudioPlayerActions();
  const matchTrackPlayback = useTrackPlaybackMatcher();

  // The same key LibraryAllTab runs, so both share one request.
  const { data } = useQuery(likedTracksQueryOpts(page));

  const tracks = data?.error === false ? data.data.tracks : [];
  const total = data?.error === false ? data.data.total : 0;

  // Raw rows keep each track's own cover and artist as the queue advances.
  const handlePlayTrack = (track: TrackListItemType) => {
    audioPlayer.playTracks(tracks, { startTrackId: track.id });
  };
  return (
    <LibraryAllTab
      headingRef={headingRef}
      queryOpts={likedTracksQueryOpts(page)}
      getItems={data => data.tracks}
      renderCard={track => (
        <TrackItem
          {...trackRowProps(track)}
          variant="library"
          {...matchTrackPlayback(track.id)}
          onPlay={() => handlePlayTrack(track)}
          showActionsMenu
        />
      )}
      currentPage={page}
      perPage={LIKED_TRACKS_PER_PAGE}
      noun={LIKED_TRACK_NOUN}
      emptyIcon={Heart}
      emptyMessage="No liked tracks yet. Tap the heart on any track to add it here."
      onPageChange={page => patchSearch({ likedTracksPage: page })}
      gridClassName={TRACK_LIST_CONTAINER_CLASS}
      skeletonCard={<TrackRowSkeleton />}
      toolbarStartSlot={
        <LikedViewBreadcrumb
          back={back}
          title="Liked Tracks"
          headingRef={headingRef}
          count={data?.error === false ? pluralize(total, "track") : undefined}
        />
      }
    />
  );
}
