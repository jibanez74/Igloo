import { Link, type LinkProps } from "@tanstack/react-router";
import type { LucideIcon } from "lucide-react";
import { Play } from "lucide-react";
import type { ReactNode } from "react";

import WatchProgressBar from "@/components/shared/WatchProgressBar";
import { usePosterFallback } from "@/hooks/usePosterFallback";
import { artworkSrcSet, CARD_IMAGE_WIDTHS } from "@/lib/artwork-srcset";
import {
  CARD_ACTION_REVEAL_CLASS,
  CARD_FOCUS_WITHIN_RING_CLASS,
  CARD_MEDIA_HOVER_CLASS,
  CARD_OVERLAY_REVEAL_CLASS,
  CARD_PLAY_TOUCH_CLASS,
  CARD_SURFACE_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  FORCED_COLORS_EDGE_CLASS,
  MEDIA_FALLBACK_SURFACE_CLASS,
  MOTION_LOADING_STATE_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";

const POSTER_SCRIM_CLASS =
  "absolute inset-x-0 bottom-0 h-[60%] bg-linear-to-t from-black via-black/90 via-50% to-transparent";
export type PosterCardWatchProgress = { progressSec: number; durationSec: number };

/** An icon-only button: without `playLabel` it would be unnamed. */
type PosterCardPlayProps =
  | { playLink: LinkProps; playLabel: string }
  | { playLink?: undefined; playLabel?: never };

type PosterCardProps = {
  detailsLink: LinkProps | { href: string };
  posterUrl: string;
  fallbackIcon: LucideIcon;
  title: string;
  subtitle?: string;
  detailsLabel: string;
  watchProgress?: PosterCardWatchProgress;
  badge?: ReactNode;
  /** Outside the poster link; always shown where there is no hover. */
  actions?: ReactNode;
  onPrefetch?: () => void;
} & PosterCardPlayProps;

const POSTER_ACTIONS_CLASS =
  "absolute top-2 right-2 z-10 opacity-0 group-focus-within:opacity-100 group-hover:opacity-100 has-data-[state=open]:opacity-100 pointer-coarse:opacity-100";

/** The percent is announced through the link label; the bar is decorative. */
export default function PosterCard({
  detailsLink,
  playLink,
  posterUrl,
  fallbackIcon: FallbackIcon,
  title,
  subtitle,
  detailsLabel,
  playLabel,
  watchProgress,
  badge,
  actions,
  onPrefetch,
}: PosterCardProps) {
  const { showPoster, onError } = usePosterFallback(posterUrl);

  const hasProgress = watchProgress !== undefined && watchProgress.durationSec > 0;

  const posterContent = (
    <>
      <div className="relative aspect-2/3 bg-muted">
        {showPoster ? (
          <img
            src={posterUrl}
            srcSet={artworkSrcSet(posterUrl)}
            sizes={CARD_IMAGE_WIDTHS}
            alt=""
            width={500}
            height={750}
            loading="lazy"
            decoding="async"
            fetchPriority="low"
            className={cn("size-full object-cover", CARD_MEDIA_HOVER_CLASS)}
            onError={onError}
          />
        ) : (
          <div
            className={cn(
              "flex size-full items-center justify-center",
              MEDIA_FALLBACK_SURFACE_CLASS,
            )}
          >
            <FallbackIcon className="size-10" aria-hidden="true" />
          </div>
        )}
        {playLink && (
          <div
            className={cn(
              CARD_OVERLAY_REVEAL_CLASS,
              "absolute inset-0 flex items-center justify-center bg-black/30 opacity-0 group-focus-within:opacity-100 group-hover:opacity-100",
            )}
            aria-hidden="true"
          />
        )}
        {badge}
        {/* Near-opaque behind the text, clear of poster lettering. */}
        <div className={POSTER_SCRIM_CLASS} />
        {hasProgress && (
          <WatchProgressBar
            progressSec={watchProgress.progressSec}
            durationSec={watchProgress.durationSec}
            trackClassName="bg-white/25"
            className="absolute inset-x-0 bottom-0 rounded-none"
            fillClassName=""
          />
        )}
      </div>
      <div className="absolute inset-x-0 bottom-0 p-3">
        <h3 className="line-clamp-2 text-sm/tight font-semibold text-white drop-shadow-lg">
          {title}
        </h3>
        {subtitle && <p className="mt-0.5 text-xs text-white/80 drop-shadow-lg">{subtitle}</p>}
      </div>
    </>
  );
  return (
    <article
      className={cn(CARD_SURFACE_CLASS, "min-w-0", CARD_FOCUS_WITHIN_RING_CLASS)}
      onMouseEnter={onPrefetch}
      onFocus={onPrefetch}
    >
      <div className="relative">
        {"href" in detailsLink ? (
          <a
            href={detailsLink.href}
            target="_blank"
            rel="noopener noreferrer"
            className={cn("block rounded-xl", FOCUS_VISIBLE_RING_CLASS)}
            aria-label={detailsLabel}
          >
            {posterContent}
          </a>
        ) : (
          <Link
            {...detailsLink}
            className={cn("block rounded-xl", FOCUS_VISIBLE_RING_CLASS)}
            aria-label={detailsLabel}
          >
            {posterContent}
          </Link>
        )}
      </div>
      {playLink && (
        <Link
          {...playLink}
          className={cn(
            CARD_ACTION_REVEAL_CLASS,
            CARD_PLAY_TOUCH_CLASS,
            FOCUS_VISIBLE_RING_CLASS,
            FORCED_COLORS_EDGE_CLASS,
            "absolute top-1/2 left-1/2 z-10 flex size-14 -translate-1/2 scale-90 items-center justify-center rounded-full bg-primary text-primary-foreground opacity-0 shadow-lg shadow-black/30 group-focus-within:scale-100 group-focus-within:opacity-100 group-hover:scale-100 group-hover:opacity-100 hover:bg-primary/90 focus-visible:scale-100 focus-visible:opacity-100",
          )}
          aria-label={playLabel}
        >
          <Play className="size-7 fill-current" aria-hidden="true" />
        </Link>
      )}
      {actions && (
        <div className={cn(CARD_ACTION_REVEAL_CLASS, POSTER_ACTIONS_CLASS)}>{actions}</div>
      )}
    </article>
  );
}

// The text bars sit inside the box as the title does: a section below would
// shrink every grid when the cards land.
export function PosterCardSkeleton() {
  return (
    <div
      className={cn(
        "min-w-0 overflow-hidden rounded-xl border border-border bg-card",
        MOTION_LOADING_STATE_CLASS,
      )}
    >
      <div className="relative aspect-2/3 bg-muted">
        <div className={POSTER_SCRIM_CLASS} />
        <div className="absolute inset-x-0 bottom-0 p-3">
          <div className="h-4 w-3/4 rounded-sm bg-white/25" />
          <div className="mt-2 h-3 w-1/2 rounded-sm bg-white/20" />
        </div>
      </div>
    </div>
  );
}
