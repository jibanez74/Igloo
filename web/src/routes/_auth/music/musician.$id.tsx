import { useRef, useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  Disc3,
  Music,
  ListOrdered,
  MoreHorizontal,
} from "lucide-react";
import {
  authUserFrom,
  authUserQueryOpts,
  musicianDetailsQueryOpts,
  warmLikedTrackIds,
} from "@/lib/query-opts";
import { unwrapString, unwrapInt } from "@/lib/nullable";
import { getMediaImageUrl } from "@/lib/media-image-url";
import { parseRouteId } from "@/lib/route-id";
import { listenHead, routeHead } from "@/lib/route-head";
import MediaDetailGuard from "@/components/shared/MediaDetailGuard";
import DetailSkipLinks from "@/components/shared/DetailSkipLinks";
import AlbumCard from "@/components/music/AlbumCard";
import MusicDetailArt from "@/components/music/MusicDetailArt";
import MusicDetailBackdrop from "@/components/music/MusicDetailBackdrop";
import MusicGenreList from "@/components/music/MusicGenreList";
import PlayShuffleButtons from "@/components/music/PlayShuffleButtons";
import MusicStatList, {
  MusicDurationChip,
  MusicStatChip,
} from "@/components/music/MusicStatList";
import MusicDetailBackNav from "@/components/music/MusicDetailBackNav";
import MusicDetailSkeleton from "@/components/music/MusicDetailSkeleton";
import CatalogLink from "@/components/music/CatalogLink";
import MusicianBio from "@/components/music/MusicianBio";
import FixMatchDialog from "@/components/music/FixMatchDialog";
import MusicMatchMenuItems from "@/components/music/MusicMatchMenuItems";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { useMusicMatchActions } from "@/hooks/useMusicMatchActions";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { useTrackPlaybackMatcher } from "@/hooks/useTrackPlaybackMatcher";
import TrackItem from "@/components/music/TrackItem";
import VirtualTrackList from "@/components/music/VirtualTrackList";
import { formatDuration, pluralize } from "@/lib/format";
import { convertToAudioTrack } from "@/lib/audio-utils";
import { trackRowProps } from "@/lib/track-row-props";
import {
  DETAIL_PAGE_CONTENT_ENTER_CLASS,
  DETAIL_RAIL_HEADING_CLASS,
  DETAIL_TRACK_LIST_CONTAINER_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  LIBRARY_POSTER_GRID_CLASS,
  MUSIC_DETAIL_ACTIONS_CLASS,
  MUSIC_DETAIL_HERO_ROW_CLASS,
  MUSIC_DETAIL_SHELL_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";
import type { MusicianAlbumType, MusicianDetailsResponseType } from "@/types/music";
import type { PlayableTrackData } from "@/types/audio-player";

type MusicianHeadData = {
  name: string;
  albumCount: number;
  trackCount: number;
};

const MUSICIAN_FALLBACK_HEAD = routeHead("Musician");

function musicianHead(musician: MusicianHeadData | null | undefined) {
  if (!musician) return MUSICIAN_FALLBACK_HEAD;

  return listenHead(
    musician.name,
    `${pluralize(musician.albumCount, "album")}, ${pluralize(musician.trackCount, "track")}`,
  );
}

export const Route = createFileRoute("/_auth/music/musician/$id")({
  loader: async ({ context, params }) => {
    const musicianId = parseRouteId(params.id);
    if (musicianId == null) return { musician: null };

    warmLikedTrackIds(context.queryClient);
    const res = await context.queryClient.query({
      ...musicianDetailsQueryOpts(musicianId),
      staleTime: "static",
    });
    if (res.error || !res.data.musician) return { musician: null };

    return {
      musician: {
        name: res.data.musician.name,
        albumCount: res.data.albums.length,
        trackCount: res.data.tracks.length,
      },
    };
  },
  head: ({ loaderData }) => musicianHead(loaderData?.musician),
  pendingComponent: MusicianDetailsSkeleton,
  component: MusicianDetailsPage,
});

// One skeleton serves the router's pending view, while the loader waits, and
// the guard's, so the two cannot drift apart (design-system §3.4).
function MusicianDetailsSkeleton() {
  // It holds a place for the admin "More options" button only when the loaded
  // page will show one; _auth's beforeLoad has already cached the user.
  const { data } = useQuery(authUserQueryOpts());
  const isAdmin = authUserFrom(data)?.is_admin === true;

  return <MusicDetailSkeleton variant="musician" withMenu={isAdmin} />;
}

function MusicianDetailsPage() {
  const { id } = Route.useParams();
  const musicianId = parseRouteId(id);

  // A malformed id never reaches the API: the query options disable
  // themselves for the zero sentinel, and the page goes straight to
  // not-found rather than sitting on a skeleton.
  const { data, isPending, isError, refetch } = useQuery(
    musicianDetailsQueryOpts(musicianId ?? 0),
  );

  return (
    <MediaDetailGuard
      onRetry={() => void refetch()}
      id={musicianId}
      noun="musician"
      back="music"
      isPending={isPending}
      isError={isError}
      data={data}
      payload={data?.data?.musician ? data.data : null}
      skeleton={<MusicianDetailsSkeleton />}
    >
      {(loaded, id) => <MusicianDetailsContent key={id} {...loaded} />}
    </MediaDetailGuard>
  );
}

function MusicianDetailsContent({
  musician,
  albums,
  tracks,
  genres,
  total_duration,
}: MusicianDetailsResponseType) {
  const audioPlayer = useAudioPlayerActions();
  const matchTrackPlayback = useTrackPlaybackMatcher();

  const thumbUrl = getMediaImageUrl(unwrapString(musician.thumb)) ?? "";
  // The band behind the hero prefers the wide background image to the photo,
  // which the round art beside the name already shows.
  const fanartUrl = getMediaImageUrl(unwrapString(musician.fanart)) ?? "";
  const summary = unwrapString(musician.summary);
  const spotifyUrl = musician.spotify_url;
  const musicBrainzUrl = musician.musicbrainz_url;

  const { data: userData } = useQuery(authUserQueryOpts());
  const isAdmin = authUserFrom(userData)?.is_admin === true;
  const [isFixMatchOpen, setIsFixMatchOpen] = useState(false);
  const moreOptionsButtonRef = useRef<HTMLButtonElement | null>(null);
  const matchActions = useMusicMatchActions({
    kind: "musician",
    id: musician.id,
    label: musician.name,
  });

  // A musician's tracks span every album they appear on, so each row carries its
  // own album title and cover. Keep them as PlayableTrackData and hand them to
  // the player, or the queue-wide fallback shows the musician's name in the
  // album slot and their photo as the cover for every track. Only the artist is
  // genuinely queue-wide here, so that one is filled in from the page.
  const playableTracks: PlayableTrackData[] = tracks.map((track) => ({
    id: track.id,
    title: track.title,
    duration: track.duration,
    codec: track.codec,
    bit_rate: track.bit_rate,
    album_id: track.album_id,
    album_title: track.album_title,
    album_cover: track.album_cover,
    musician_id: { Int64: musician.id, Valid: true },
    musician_name: { String: musician.name, Valid: true },
  }));

  const albumInfo = {
    cover: thumbUrl || null,
    title: musician.name,
    musician: musician.name,
  };

  const startMusicianQueue = (shuffle: boolean) => {
    if (playableTracks.length === 0) return;

    const audioTracks = playableTracks.map(convertToAudioTrack);
    if (shuffle) {
      audioPlayer.shuffleQueue(audioTracks, albumInfo, playableTracks);
    } else {
      audioPlayer.playQueue(audioTracks, albumInfo, playableTracks);
    }
  };

  // playTrackFromList (not playQueue) so a click on the current row toggles
  // play/pause instead of restarting — the row button is labeled "Pause X"
  // there. The list is rotated to start at the clicked track, which is what the
  // page has always done, and passing the raw rows keeps each track's own album
  // details as the queue advances.
  const handlePlayTrack = (trackId: number) => {
    const trackIndex = playableTracks.findIndex((t) => t.id === trackId);
    if (trackIndex < 0) return;

    audioPlayer.playTrackFromList(
      [
        ...playableTracks.slice(trackIndex),
        ...playableTracks.slice(0, trackIndex),
      ],
      trackId,
    );
  };

  // Screen reader announcement summarizing the page
  const pageAnnouncement = `${musician.name}. ${pluralize(albums.length, "album")}, ${pluralize(tracks.length, "track")}. Total duration: ${formatDuration(total_duration)}.${genres.length > 0 ? ` Genres: ${genres.join(", ")}.` : ""}`;
  const pageAnnouncementId = `musician-${musician.id}-summary`;

  return (
    <article
      className="w-full min-w-0 pb-6 sm:pb-10"
      aria-labelledby="musician-name"
      aria-describedby={pageAnnouncementId}
    >
      {/* Screen reader announcement */}
      <span id={pageAnnouncementId} className="sr-only">
        {pageAnnouncement}
      </span>

      <DetailSkipLinks
        titleHref="#musician-name"
        titleLabel="Skip to musician info"
        sections={[
          albums.length > 0 && {
            href: "#discography-heading",
            label: "Skip to discography",
          },
          tracks.length > 0 && {
            href: "#tracks-heading",
            label: "Skip to all tracks",
          },
        ]}
      />

      <div className={cn(DETAIL_PAGE_CONTENT_ENTER_CLASS)}>
        <MusicDetailBackdrop imageUrl={fanartUrl || thumbUrl} />
      </div>

      <div className={MUSIC_DETAIL_SHELL_CLASS}>
        <div
          className={cn(
            DETAIL_PAGE_CONTENT_ENTER_CLASS,
            "delay-75 motion-reduce:delay-0",
          )}
        >
          {/* Header section */}
          <header className={MUSIC_DETAIL_HERO_ROW_CLASS}>
            <MusicDetailArt
              variant="musician"
              src={thumbUrl}
              name={musician.name}
            />

            {/* Musician info */}
            <div className="flex min-w-0 flex-1 flex-col text-center lg:text-left">
              {/* Name */}
              <h1
                id="musician-name"
                tabIndex={-1}
                className={cn(
                  "max-w-full min-w-0 rounded-sm text-2xl font-bold text-balance wrap-break-word text-foreground sm:text-3xl md:text-4xl lg:text-5xl",
                  FOCUS_VISIBLE_RING_CLASS,
                )}
                title={musician.name}
              >
                {musician.name}
              </h1>

              {summary && <MusicianBio text={summary} />}

              <MusicGenreList genres={genres} />

              <MusicStatList label="Musician statistics">
                <MusicStatChip icon={Disc3}>
                  {pluralize(albums.length, "album")}
                </MusicStatChip>
                <MusicStatChip icon={Music}>
                  {pluralize(tracks.length, "track")}
                </MusicStatChip>
                <MusicDurationChip ms={total_duration} />
              </MusicStatList>

              {/* Play buttons, and the admin's options */}
              {(tracks.length > 0 || isAdmin) && (
                <div className={MUSIC_DETAIL_ACTIONS_CLASS}>
                  {tracks.length > 0 && (
                    <PlayShuffleButtons
                      playLabel="Play All"
                      playAriaLabel={`Play all ${pluralize(tracks.length, "track")} by ${musician.name}`}
                      shuffleAriaLabel={`Shuffle play all ${pluralize(tracks.length, "track")} by ${musician.name}`}
                      onPlay={() => startMusicianQueue(false)}
                      onShuffle={() => startMusicianQueue(true)}
                    />
                  )}

                  {isAdmin && (
                    <DropdownMenu>
                      <DropdownMenuTrigger asChild>
                        <Button
                          type="button"
                          ref={moreOptionsButtonRef}
                          variant="outline"
                          shape="pill"
                          size="lg"
                          className="self-center font-semibold sm:self-auto sm:px-4"
                          aria-label="More options"
                        >
                          <MoreHorizontal className="size-4" aria-hidden="true" />
                        </Button>
                      </DropdownMenuTrigger>
                      <DropdownMenuContent align="end">
                        <MusicMatchMenuItems
                          actions={matchActions}
                          locked={musician.match_locked}
                          onFixMatch={() => setIsFixMatchOpen(true)}
                        />
                      </DropdownMenuContent>
                    </DropdownMenu>
                  )}
                </div>
              )}

              {isAdmin && (
                <FixMatchDialog
                  open={isFixMatchOpen}
                  onOpenChange={setIsFixMatchOpen}
                  restoreFocusRef={moreOptionsButtonRef}
                  target={{ kind: "musician", id: musician.id, name: musician.name }}
                />
              )}

              {(spotifyUrl || musicBrainzUrl) && (
                <div className="mt-4 flex flex-wrap justify-center gap-x-6 gap-y-2 lg:justify-start">
                  {spotifyUrl && (
                    <CatalogLink provider="spotify" href={spotifyUrl} name={musician.name} />
                  )}
                  {musicBrainzUrl && (
                    <CatalogLink provider="musicBrainz" href={musicBrainzUrl} name={musician.name} />
                  )}
                </div>
              )}

            </div>
          </header>
        </div>

        <div
          className={cn(
            DETAIL_PAGE_CONTENT_ENTER_CLASS,
            "space-y-8 delay-150 motion-reduce:delay-0 sm:space-y-10",
          )}
        >
          {/* Discography section */}
          {albums.length > 0 && (
            <section aria-labelledby="discography-heading">
              <h2
                id="discography-heading"
                tabIndex={-1}
                className={cn(DETAIL_RAIL_HEADING_CLASS, "flex items-center gap-2")}
              >
                <Disc3 className="size-5 text-primary" aria-hidden="true" />
                Discography
              </h2>

              <div className={LIBRARY_POSTER_GRID_CLASS}>
                {albums.map((album) => (
                  <AlbumCard
                    key={album.id}
                    album={{
                      id: album.id,
                      title: album.title,
                      cover: album.cover,
                      musician: { String: musician.name, Valid: true },
                      year: album.year,
                    }}
                    subtitle={albumSubtitle(album)}
                  />
                ))}
              </div>
            </section>
          )}

          {/* All Tracks section */}
          {tracks.length > 0 && (
            <section aria-labelledby="tracks-heading">
              <h2
                id="tracks-heading"
                tabIndex={-1}
                className={cn(DETAIL_RAIL_HEADING_CLASS, "flex items-center gap-2")}
              >
                <ListOrdered
                  className="size-5 text-primary"
                  aria-hidden="true"
                />
                All Tracks
              </h2>

              {/* Virtual: a long discography would otherwise build every
                  row up front. */}
              <VirtualTrackList
                className={DETAIL_TRACK_LIST_CONTAINER_CLASS}
                label="All tracks"
                count={playableTracks.length}
                setSize={playableTracks.length}
                getItemKey={(index) => playableTracks[index].id}
                divided
                renderRow={(index) => {
                  const track = playableTracks[index];
                  return (
                    <TrackItem
                      {...trackRowProps(track)}
                      musicianId={null}
                      subtitle={unwrapString(track.album_title) ?? "Unknown Album"}
                      variant="musician"
                      {...matchTrackPlayback(track.id)}
                      onPlay={() => handlePlayTrack(track.id)}
                    />
                  );
                }}
              />
            </section>
          )}

          <MusicDetailBackNav tab="musicians" label="Back to Musicians" />
        </div>
      </div>
    </article>
  );
}

function albumSubtitle(album: MusicianAlbumType) {
  const year = unwrapInt(album.year);
  const trackCount = pluralize(album.track_count, "track");

  return year ? `${year} · ${trackCount}` : trackCount;
}
