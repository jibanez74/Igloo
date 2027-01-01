import { Skeleton } from "@/components/ui/skeleton";
import { Link } from "@tanstack/react-router";
import { noop, useQueryClient } from "@tanstack/react-query";
import { User } from "lucide-react";
import { musicianDetailsQueryOpts } from "@/lib/query-opts";
import { usePosterFallback } from "@/hooks/usePosterFallback";
import {
  CARD_FOCUS_WITHIN_RING_CLASS,
  CARD_MEDIA_HOVER_CLASS,
  CARD_SURFACE_CLASS,
  MOTION_LOADING_STATE_CLASS,
} from "@/lib/constants";
import { unwrapString } from "@/lib/nullable";
import { getMediaImageUrl } from "@/lib/media-image-url";
import { pluralize } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { SimpleMusicianType } from "@/types/music";

type MusicianCardProps = { musician: SimpleMusicianType };

export default function MusicianCard({ musician }: MusicianCardProps) {
  const { id, name, thumb, album_count, track_count } = musician;
  const queryClient = useQueryClient();

  const thumbUrl = getMediaImageUrl(unwrapString(thumb)) ?? "";
  const { showPoster: showThumb, onError } = usePosterFallback(thumbUrl);

  const handlePrefetch = () => queryClient.query(musicianDetailsQueryOpts(id)).catch(noop);
  return (
    <article
      className={cn(CARD_SURFACE_CLASS, CARD_FOCUS_WITHIN_RING_CLASS, "p-4")}
      onMouseEnter={handlePrefetch}
      onFocus={handlePrefetch}
    >
      <Link
        to="/music/musician/$id"
        params={{ id: id.toString() }}
        className="block rounded-xl focus-visible:outline-hidden"
        aria-label={`${name}, ${pluralize(album_count, "album")}, ${pluralize(track_count, "track")}`}
      >
        <div className="relative mx-auto mb-3 aspect-square w-full max-w-32 overflow-hidden rounded-full bg-muted">
          {showThumb ? (
            <img
              src={thumbUrl}
              alt=""
              width={256}
              height={256}
              loading="lazy"
              decoding="async"
              fetchPriority="low"
              className={cn("size-full object-cover", CARD_MEDIA_HOVER_CLASS)}
              onError={onError}
            />
          ) : (
            <div className="flex size-full items-center justify-center">
              <User className="size-10 text-muted-foreground" aria-hidden="true" />
            </div>
          )}
        </div>
        {/* Half the card's side padding, so a long word fits on one line. */}
        <div className="-mx-2 text-center">
          <h3 className="line-clamp-2 text-sm font-semibold wrap-break-word text-foreground">
            {name}
          </h3>
          <p className="mt-0.5 text-xs text-muted-foreground">
            {pluralize(album_count, "album")} · {pluralize(track_count, "track")}
          </p>
        </div>
      </Link>
    </article>
  );
}

export function MusicianCardSkeleton() {
  return (
    <div className={cn("rounded-xl border border-border bg-card p-4", MOTION_LOADING_STATE_CLASS)}>
      <Skeleton className="mx-auto mb-3 aspect-square w-full max-w-32 rounded-full" />
      <Skeleton className="mx-auto h-4 w-3/4" />
      <Skeleton className="mx-auto mt-2 h-3 w-1/2" />
    </div>
  );
}
