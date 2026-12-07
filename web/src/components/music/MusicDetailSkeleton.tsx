import { Skeleton } from "@/components/ui/skeleton";
import { MusicDetailArtSkeleton } from "@/components/music/MusicDetailArt";
import { MusicDetailBackdropSkeleton } from "@/components/music/MusicDetailBackdrop";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import {
  LIBRARY_POSTER_GRID_CLASS,
  MOTION_LOADING_STATE_CLASS,
  MUSIC_DETAIL_ACTIONS_CLASS,
  MUSIC_DETAIL_HERO_ROW_CLASS,
  MUSIC_DETAIL_SHELL_CLASS,
} from "@/lib/constants";

type MusicDetailSkeletonProps = {
  variant: "album" | "musician" | "playlist";
  withMenu?: boolean;
};

// Built from the same MUSIC_DETAIL_* rows and art sizes as the pages (§3.4).
export default function MusicDetailSkeleton({
  variant,
  withMenu = false,
}: MusicDetailSkeletonProps) {
  const label = `Loading ${variant} details`;

  return (
    <SkeletonStatus label={label} className={MOTION_LOADING_STATE_CLASS}>
      {variant === "playlist" ? (
        <PlaylistSkeleton />
      ) : (
        <HeroSkeleton isMusician={variant === "musician"} withMenu={withMenu} />
      )}
    </SkeletonStatus>
  );
}

function HeroSkeleton({
  isMusician,
  withMenu,
}: {
  isMusician: boolean;
  withMenu: boolean;
}) {
  return (
    <>
      <MusicDetailBackdropSkeleton />

      <div className={MUSIC_DETAIL_SHELL_CLASS}>
        <div className={MUSIC_DETAIL_HERO_ROW_CLASS}>
          <MusicDetailArtSkeleton variant={isMusician ? "musician" : "album"} />

          <div className="min-w-0 flex-1 text-center lg:text-left">
            <Skeleton className="mx-auto h-10 max-w-lg lg:mx-0" />
            <Skeleton className="mx-auto mt-3 h-6 max-w-xs lg:mx-0" />
            {isMusician ? (
              <>
                <GenrePillsSkeleton />
                <StatPillsSkeleton />
              </>
            ) : (
              <>
                <StatPillsSkeleton />
                <GenrePillsSkeleton />
              </>
            )}
            <ActionsSkeleton withMenu={withMenu} />
          </div>
        </div>

        <div className="space-y-8 sm:space-y-10">
          {isMusician && (
            <div>
              <Skeleton className="mb-4 h-7 w-40" />
              <div className={LIBRARY_POSTER_GRID_CLASS}>
                {Array.from({ length: 6 }).map((_, i) => (
                  <div
                    key={i}
                    className="overflow-hidden rounded-xl border border-border bg-card"
                  >
                    <Skeleton className="aspect-square rounded-none" />
                    <div className="space-y-2 p-3">
                      <div className="h-4 w-3/4 rounded-sm bg-accent" />
                      <div className="h-3 w-1/2 rounded-sm bg-accent" />
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}

          <div>
            {isMusician && <Skeleton className="mb-4 h-7 w-32" />}
            <TrackRowsSkeleton />
          </div>
        </div>
      </div>
    </>
  );
}

function StatPillsSkeleton() {
  return (
    <div className="mt-4 flex flex-wrap justify-center gap-2 sm:gap-3 lg:justify-start">
      <Skeleton className="h-8 w-28 rounded-full" />
      <Skeleton className="h-8 w-24 rounded-full" />
      <Skeleton className="h-8 w-24 rounded-full" />
    </div>
  );
}

function GenrePillsSkeleton() {
  return (
    <div className="mt-4 flex flex-wrap justify-center gap-2 lg:justify-start">
      <Skeleton className="h-7 w-20 rounded-full" />
      <Skeleton className="h-7 w-24 rounded-full" />
    </div>
  );
}

function ActionsSkeleton({ withMenu }: { withMenu: boolean }) {
  return (
    <div className={MUSIC_DETAIL_ACTIONS_CLASS}>
      <Skeleton className="h-10 w-full rounded-full sm:w-32" />
      <Skeleton className="h-10 w-full rounded-full sm:w-28" />
      {withMenu && (
        <Skeleton className="h-10 w-12 self-center rounded-full sm:self-auto" />
      )}
    </div>
  );
}

function PlaylistSkeleton() {
  return (
    <>
      <div className={MUSIC_DETAIL_HERO_ROW_CLASS}>
        <MusicDetailArtSkeleton variant="playlist" />

        <div className="min-w-0 flex-1 text-center lg:text-left">
          <Skeleton className="mx-auto h-8 max-w-lg sm:h-9 md:h-10 lg:mx-0 lg:h-12" />
          <div className="mt-4 flex flex-wrap items-center justify-center gap-x-3 gap-y-2 sm:gap-x-4 lg:justify-start">
            <Skeleton className="h-4 w-16 sm:h-5 lg:h-6" />
            <Skeleton className="h-4 w-14 sm:h-5 lg:h-6" />
          </div>
          <ActionsSkeleton withMenu={false} />
        </div>
      </div>

      <Skeleton className="mb-4 h-7 w-24 sm:h-8" />
      <TrackRowsSkeleton />
    </>
  );
}

function TrackRowsSkeleton() {
  return (
    <div className="space-y-2">
      {Array.from({ length: 8 }).map((_, i) => (
        <div
          key={i}
          className="flex h-14 items-center gap-4 rounded-lg bg-muted/50"
        >
          <div className="ml-4 h-4 w-6 rounded-sm bg-accent" />
          <div className="h-4 max-w-xs flex-1 rounded-sm bg-accent" />
          <div className="mr-4 h-4 w-16 rounded-sm bg-accent" />
        </div>
      ))}
    </div>
  );
}
