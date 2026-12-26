import { usePosterFallback } from "@/hooks/usePosterFallback";
import {
  DETAIL_HERO_SCRIM_BOTTOM_CLASS,
  DETAIL_HERO_SCRIM_FADE_CLASS,
  DETAIL_HERO_SCRIM_SIDE_CLASS,
  MEDIA_FALLBACK_SURFACE_CLASS,
} from "@/lib/constants";
import { HERO_POSTER_WIDTHS, artworkSrcSet } from "@/lib/artwork-srcset";
import { cn } from "@/lib/utils";

type DetailBackdropProps = { backdropUrl: string | null; posterUrl?: string | null };

export default function DetailBackdrop({ backdropUrl, posterUrl = null }: DetailBackdropProps) {
  const { showPoster, onError } = usePosterFallback(posterUrl ?? "");
  return (
    <div className="relative size-full overflow-hidden" aria-hidden="true">
      {backdropUrl ? (
        <img src={backdropUrl} alt="" className="size-full object-cover" />
      ) : (
        <>
          {/* So the literal scrims never meet a themed surface (§1.2). */}
          <div className={cn("absolute inset-0", MEDIA_FALLBACK_SURFACE_CLASS)} />
          {showPoster && (
            // Scaled past the edges so the blur has no visible border. The
            // copy the hero's poster takes: one request for both.
            <img
              src={posterUrl ?? undefined}
              srcSet={artworkSrcSet(posterUrl ?? "")}
              sizes={HERO_POSTER_WIDTHS}
              alt=""
              onError={onError}
              className="absolute inset-0 size-full scale-110 object-cover blur-2xl"
            />
          )}
        </>
      )}
      <div className={DETAIL_HERO_SCRIM_SIDE_CLASS} />
      <div className={DETAIL_HERO_SCRIM_BOTTOM_CLASS} />
      <div className={DETAIL_HERO_SCRIM_FADE_CLASS} />
    </div>
  );
}
