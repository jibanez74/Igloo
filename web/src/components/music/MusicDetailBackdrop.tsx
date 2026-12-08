import { usePosterFallback } from "@/hooks/usePosterFallback";
import { cn } from "@/lib/utils";

const BAND_CLASS =
  "h-44 w-full sm:h-52 md:aspect-21/9 md:h-auto md:max-h-[min(42vh,22rem)] md:min-h-48";
// The negative margins cancel the shell's padding on three sides.
const BAND_SHELL_CLASS = "relative -mx-4 -mt-6 sm:-mx-6 lg:-mx-8";
const BAND_SCRIM_CLASS =
  "absolute inset-0 bg-linear-to-t from-background via-background/60 to-transparent";

type MusicDetailBackdropProps = {
  imageUrl: string;
};

// Aria-hidden: it repeats the cover. No fallback icon: the cover block
// already shows one, and a second read as a glitch.
export default function MusicDetailBackdrop({
  imageUrl,
}: MusicDetailBackdropProps) {
  const { showPoster: showImage, onError } = usePosterFallback(imageUrl);

  return (
    <div
      data-slot="music-detail-band"
      className={BAND_SHELL_CLASS}
      aria-hidden="true"
    >
      {showImage ? (
        <img
          src={imageUrl}
          alt=""
          loading="lazy"
          decoding="async"
          fetchPriority="low"
          className={cn(BAND_CLASS, "object-cover object-center")}
          onError={onError}
        />
      ) : (
        <div className={cn(BAND_CLASS, "bg-muted")} />
      )}
      <div className={BAND_SCRIM_CLASS} />
    </div>
  );
}

export function MusicDetailBackdropSkeleton() {
  return (
    <div
      data-slot="music-detail-band"
      className={BAND_SHELL_CLASS}
      aria-hidden="true"
    >
      <div className={cn(BAND_CLASS, "bg-muted")} />
      <div className={BAND_SCRIM_CLASS} />
    </div>
  );
}
