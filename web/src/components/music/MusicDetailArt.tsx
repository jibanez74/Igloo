import { Disc3, ListMusic, User } from "lucide-react";
import { usePosterFallback } from "@/hooks/usePosterFallback";
import { PLAYLIST_COLLAGE_SIZE } from "@/lib/playlist-art";
import { cn } from "@/lib/utils";

type MusicDetailArtVariant = "album" | "musician" | "playlist";

// The skeleton reads the same entries, so it cannot drift (§3.4).
const ART_BY_VARIANT = {
  album: {
    figureClassName: "lg:pt-1",
    boxClassName: "w-44 rounded-xl sm:w-52 md:w-64 lg:w-72",
    fallbackClassName: "bg-muted",
    iconClassName: "text-muted-foreground",
    icon: Disc3,
    emptyLabel: "No cover available",
    alt: (name: string) => `Album cover for ${name}`,
  },
  musician: {
    figureClassName: "",
    boxClassName: "w-48 rounded-full md:w-56 lg:w-64",
    fallbackClassName: "bg-muted",
    iconClassName: "text-muted-foreground",
    icon: User,
    emptyLabel: "No image available",
    alt: (name: string) => `Photo of ${name}`,
  },
  playlist: {
    figureClassName: "",
    boxClassName: "w-40 rounded-xl sm:w-48 lg:w-56 xl:w-64",
    fallbackClassName: "bg-linear-to-br from-muted via-muted to-primary/30",
    iconClassName: "text-primary/20",
    icon: ListMusic,
    emptyLabel: "No cover available",
    alt: (name: string) => `Playlist cover for ${name}`,
  },
} as const;

const FIGURE_CLASS = "mx-auto shrink-0 lg:mx-0";

type MusicDetailArtProps = {
  variant: MusicDetailArtVariant;
  src: string;
  /** Used only with exactly four URLs (§3.2). */
  collage?: readonly string[];
  name: string;
};

/** The page's largest above-the-fold image, so it loads eagerly (§3.3). */
export default function MusicDetailArt({
  variant,
  src,
  collage,
  name,
}: MusicDetailArtProps) {
  const art = ART_BY_VARIANT[variant];
  const isCollage = collage?.length === PLAYLIST_COLLAGE_SIZE;
  // One failure state for the whole box: a collage with a hole reads as broken.
  const { showPoster: showImage, onError } = usePosterFallback(
    isCollage ? collage.join(" ") : src,
  );
  const FallbackIcon = art.icon;

  return (
    <figure className={cn(FIGURE_CLASS, art.figureClassName)}>
      <div
        className={cn(
          "aspect-square overflow-hidden border border-primary/20 bg-muted shadow-2xl shadow-primary/10",
          art.boxClassName,
        )}
      >
        {showImage && isCollage ? (
          <div
            className="grid size-full grid-cols-2 grid-rows-2"
            role="img"
            aria-label={art.alt(name)}
          >
            {collage.map((url, slot) => (
              <img
                // Fixed cells: two tracks' albums can share a cover URL.
                key={slot}
                src={url}
                alt=""
                width={320}
                height={320}
                decoding="async"
                className="size-full min-h-0 object-cover"
                onError={onError}
              />
            ))}
          </div>
        ) : showImage ? (
          <img
            src={src}
            alt={art.alt(name)}
            width={640}
            height={640}
            decoding="async"
            className="size-full object-cover"
            onError={onError}
          />
        ) : (
          <div
            className={cn(
              "flex size-full items-center justify-center",
              art.fallbackClassName,
            )}
            role="img"
            aria-label={art.emptyLabel}
          >
            <FallbackIcon
              className={cn("size-16", art.iconClassName)}
              aria-hidden="true"
            />
          </div>
        )}
      </div>
    </figure>
  );
}

export function MusicDetailArtSkeleton({
  variant,
}: {
  variant: MusicDetailArtVariant;
}) {
  const art = ART_BY_VARIANT[variant];

  return (
    <div className={cn(FIGURE_CLASS, art.figureClassName)}>
      <div className={cn("aspect-square bg-muted", art.boxClassName)} />
    </div>
  );
}
