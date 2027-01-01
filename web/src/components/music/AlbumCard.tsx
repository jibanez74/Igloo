import { Skeleton } from "@/components/ui/skeleton";
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { noop, useQueryClient } from "@tanstack/react-query";
import { showActionFailed } from "@/lib/toast-helpers";
import { Music, Play } from "lucide-react";
import { albumDetailsQueryOpts } from "@/lib/query-opts";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { usePosterFallback } from "@/hooks/usePosterFallback";
import { artworkSrcSet, CARD_IMAGE_WIDTHS } from "@/lib/artwork-srcset";
import { Spinner } from "@/components/ui/spinner";
import {
  CARD_ACTION_REVEAL_CLASS,
  CARD_FOCUS_WITHIN_RING_CLASS,
  CARD_MEDIA_HOVER_CLASS,
  CARD_OVERLAY_REVEAL_CLASS,
  CARD_PLAY_TOUCH_CLASS,
  CARD_SURFACE_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  FORCED_COLORS_EDGE_CLASS,
  MOTION_LOADING_STATE_CLASS,
} from "@/lib/constants";
import { unwrapString } from "@/lib/nullable";
import { albumTracksForQueue } from "@/lib/audio-utils";
import { getMediaImageUrl } from "@/lib/media-image-url";
import { cn } from "@/lib/utils";
import type { SimpleAlbumType } from "@/types/music";

type AlbumCardProps = { album: SimpleAlbumType; subtitle?: string };

export default function AlbumCard({ album, subtitle }: AlbumCardProps) {
  const { id, title, cover, musician } = album;
  const queryClient = useQueryClient();
  const audioPlayer = useAudioPlayerActions();
  const [isLoading, setIsLoading] = useState(false);

  const coverUrl = getMediaImageUrl(unwrapString(cover)) ?? "";
  const { showPoster: showCover, onError } = usePosterFallback(coverUrl);

  const handlePrefetch = () => queryClient.query(albumDetailsQueryOpts(id)).catch(noop);

  const handlePlayAlbum = async (e: React.MouseEvent<HTMLButtonElement>) => {
    e.preventDefault();
    e.stopPropagation();
    if (isLoading) return;
    setIsLoading(true);

    // Claimed before the fetch: a late answer after Stop, sign-out or another
    // start must neither take the player nor toast.
    const isCurrent = audioPlayer.beginStart();

    try {
      const data = await queryClient.query(albumDetailsQueryOpts(id));

      if (!isCurrent()) {
        // A newer start or Stop owns the player now.
      } else if (data.error) {
        showActionFailed("play album", data);
      } else {
        audioPlayer.playTracks(
          albumTracksForQueue(data.data.tracks, {
            cover: unwrapString(data.data.album.cover),
            title: data.data.album.title,
            musician: unwrapString(data.data.album.musician),
          }),
        );
      }
    } catch (error) {
      console.error("Failed to load album:", error);

      if (isCurrent()) {
        showActionFailed("play album");
      }
    }

    setIsLoading(false);
  };

  const musicianName = unwrapString(musician);
  const infoLine = subtitle ?? musicianName;
  const cardLabel = subtitle
    ? `${title}, ${subtitle}`
    : `${title}${musicianName ? ` by ${musicianName}` : ""}`;
  return (
    <article
      className={cn(CARD_SURFACE_CLASS, CARD_FOCUS_WITHIN_RING_CLASS)}
      onMouseEnter={handlePrefetch}
      onFocus={handlePrefetch}
    >
      <Link
        to="/music/album/$id"
        params={{ id: id.toString() }}
        className={cn("block rounded-xl", FOCUS_VISIBLE_RING_CLASS)}
        aria-label={cardLabel}
      >
        <div className="relative aspect-square bg-muted">
          {showCover ? (
            <img
              src={coverUrl}
              srcSet={artworkSrcSet(coverUrl)}
              sizes={CARD_IMAGE_WIDTHS}
              alt=""
              width={640}
              height={640}
              loading="lazy"
              decoding="async"
              fetchPriority="low"
              className={cn("size-full object-cover", CARD_MEDIA_HOVER_CLASS)}
              onError={onError}
            />
          ) : (
            <div className="flex size-full items-center justify-center">
              <Music className="size-10 text-muted-foreground" aria-hidden="true" />
            </div>
          )}
          <div
            className={cn(
              CARD_OVERLAY_REVEAL_CLASS,
              "absolute inset-0 flex items-center justify-center bg-black/40 opacity-0 group-focus-within:opacity-100 group-hover:opacity-100",
            )}
            aria-hidden="true"
          />
        </div>
        <div className="min-h-17 p-3">
          <h3 className="line-clamp-2 text-sm/tight font-semibold text-foreground">{title}</h3>
          {infoLine && <p className="mt-1 truncate text-xs text-muted-foreground">{infoLine}</p>}
        </div>
      </Link>
      {/* eslint-disable-next-line no-restricted-syntax -- an over-media reveal
          on the cover, like the poster card's play link (§1.2, §3.2). */}
      <button
        type="button"
        onClick={handlePlayAlbum}
        aria-disabled={isLoading}
        className={cn(
          CARD_ACTION_REVEAL_CLASS,
          CARD_PLAY_TOUCH_CLASS,
          FOCUS_VISIBLE_RING_CLASS,
          FORCED_COLORS_EDGE_CLASS,
          "absolute top-1/2 left-1/2 flex size-12 -translate-x-1/2 -translate-y-[calc(50%+1rem)] scale-90 items-center justify-center rounded-full bg-primary text-primary-foreground opacity-0 shadow-lg shadow-black/30 group-focus-within:scale-100 group-focus-within:opacity-100 group-hover:scale-100 group-hover:opacity-100 hover:bg-primary/90 focus-visible:scale-100 focus-visible:opacity-100 aria-disabled:opacity-50",
        )}
        aria-label={`Play ${cardLabel}`}
      >
        {isLoading ? (
          <Spinner size="md" />
        ) : (
          <Play className="size-5 fill-current" aria-hidden="true" />
        )}
      </button>
    </article>
  );
}

export function AlbumCardSkeleton() {
  return (
    <div
      className={cn(
        "overflow-hidden rounded-xl border border-border bg-card",
        MOTION_LOADING_STATE_CLASS,
      )}
    >
      <Skeleton className="aspect-square rounded-none" />
      <div className="min-h-17 p-3">
        <Skeleton className="h-4 w-3/4" />
        <Skeleton className="mt-2 h-3 w-1/2" />
      </div>
    </div>
  );
}
