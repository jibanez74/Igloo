import type { ComponentType, ReactNode } from "react";
import type { LucideProps } from "lucide-react";
import DetailBackdrop from "@/components/shared/DetailBackdrop";
import DetailTitleHeading from "@/components/shared/DetailTitleHeading";
import DetailGenresList from "@/components/shared/DetailGenresList";
import { HERO_POSTER_WIDTHS, artworkSrcSet } from "@/lib/artwork-srcset";
import { usePosterFallback } from "@/hooks/usePosterFallback";
import {
  DETAIL_HERO_CONTENT_CLASS,
  DETAIL_HERO_CONTENT_NO_ACTIONS_CLASS,
  DETAIL_HERO_SHELL_CLASS,
  DETAIL_PAGE_CONTENT_ENTER_CLASS,
  MEDIA_FALLBACK_SURFACE_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";

type DetailHeroProps = {
  backdropUrl: string | null;
  posterUrl: string | null;
  posterAlt: string;
  placeholderIcon: ComponentType<LucideProps>;
  titleId: string;
  title: string;
  year: number | null;
  dateTime: string | null;
  tagline: string | null;
  genres: { id: number; tag: string }[];
  metadataSlot: ReactNode;
  progressSlot?: ReactNode;
  actionsSlot?: ReactNode;
};

export default function DetailHero({
  backdropUrl,
  posterUrl,
  posterAlt,
  placeholderIcon: PlaceholderIcon,
  titleId,
  title,
  year,
  dateTime,
  tagline,
  genres,
  metadataSlot,
  progressSlot,
  actionsSlot,
}: DetailHeroProps) {
  const { showPoster, onError } = usePosterFallback(posterUrl ?? "");
  return (
    <header data-slot="detail-hero" className={DETAIL_HERO_SHELL_CLASS}>
      <div className={cn(DETAIL_PAGE_CONTENT_ENTER_CLASS, "absolute inset-0")}>
        <DetailBackdrop backdropUrl={backdropUrl} posterUrl={posterUrl} />
      </div>
      <div className={cn(DETAIL_PAGE_CONTENT_ENTER_CLASS, "delay-75 motion-reduce:delay-0")}>
        <div
          className={cn(
            DETAIL_HERO_CONTENT_CLASS,
            !actionsSlot && DETAIL_HERO_CONTENT_NO_ACTIONS_CLASS,
          )}
        >
          <figure className="mx-auto mb-4 w-28 shrink-0 overflow-hidden rounded-lg border border-white/20 shadow-2xl shadow-black/40 sm:w-32 lg:hidden">
            {showPoster ? (
              <img
                src={posterUrl ?? ""}
                srcSet={artworkSrcSet(posterUrl ?? "")}
                sizes={HERO_POSTER_WIDTHS}
                alt={posterAlt}
                width={500}
                height={750}
                className="block aspect-2/3 w-full object-cover"
                onError={onError}
              />
            ) : (
              <div
                className={cn(
                  "flex aspect-2/3 w-full items-center justify-center",
                  MEDIA_FALLBACK_SURFACE_CLASS,
                )}
                role="img"
                aria-label="No poster available"
              >
                <PlaceholderIcon className="size-8" aria-hidden="true" />
              </div>
            )}
          </figure>
          <DetailTitleHeading id={titleId} title={title} year={year} dateTime={dateTime} />
          {tagline && (
            <p className="mt-2 max-w-full text-base wrap-break-word text-white/85 italic drop-shadow-md sm:text-lg">
              <q>{tagline}</q>
            </p>
          )}
          {metadataSlot}
          <DetailGenresList genres={genres} />
          {progressSlot}
          {actionsSlot}
        </div>
      </div>
    </header>
  );
}
