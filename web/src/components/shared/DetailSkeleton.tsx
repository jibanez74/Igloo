import { Skeleton } from "@/components/ui/skeleton";
import type { ReactNode } from "react";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import {
  DETAIL_HERO_CONTENT_CLASS,
  DETAIL_HERO_CONTENT_NO_ACTIONS_CLASS,
  DETAIL_HERO_SCRIM_FADE_CLASS,
  DETAIL_HERO_SHELL_CLASS,
  MOTION_LOADING_STATE_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";

// bg-background/50 vanished in light (§3.4).
const HERO_PLACEHOLDER_CLASS = "bg-foreground/10";

type DetailSkeletonProps = {
  label: string;
  /** Mirrors DetailHero's padding either way, so arrival shifts nothing. */
  withActions: boolean;
  children?: ReactNode;
};

export default function DetailSkeleton({
  label,
  withActions,
  children,
}: DetailSkeletonProps) {
  return (
    <SkeletonStatus label={label} className={MOTION_LOADING_STATE_CLASS}>
      <div className={DETAIL_HERO_SHELL_CLASS}>
        <div className="absolute inset-0 bg-muted" />
        <div className={DETAIL_HERO_SCRIM_FADE_CLASS} />

        <div
          className={cn(
            DETAIL_HERO_CONTENT_CLASS,
            "space-y-4",
            !withActions && DETAIL_HERO_CONTENT_NO_ACTIONS_CLASS,
          )}
        >
          <div className={cn("mx-auto aspect-2/3 w-28 rounded-lg sm:w-32 lg:hidden", HERO_PLACEHOLDER_CLASS)} />
          <div className={cn("mx-auto h-10 max-w-md rounded-sm lg:mx-0", HERO_PLACEHOLDER_CLASS)} />
          <div className={cn("mx-auto h-5 max-w-xs rounded-sm lg:mx-0", HERO_PLACEHOLDER_CLASS)} />
          <div className="flex flex-wrap justify-center gap-2 lg:justify-start">
            <div className={cn("h-8 w-24 rounded-full", HERO_PLACEHOLDER_CLASS)} />
            <div className={cn("h-8 w-20 rounded-full", HERO_PLACEHOLDER_CLASS)} />
            <div className={cn("h-8 w-28 rounded-full", HERO_PLACEHOLDER_CLASS)} />
          </div>
          {withActions && (
            <div className="flex flex-wrap justify-center gap-2 lg:justify-start">
              <div className={cn("h-11 w-28 rounded-md", HERO_PLACEHOLDER_CLASS)} />
              <div className={cn("h-11 w-28 rounded-md", HERO_PLACEHOLDER_CLASS)} />
              <div className={cn("h-11 w-28 rounded-md", HERO_PLACEHOLDER_CLASS)} />
            </div>
          )}
        </div>
      </div>

      <div className="mt-6 space-y-2 text-left">
        <Skeleton className="h-4 w-full" />
        <Skeleton className="h-4 w-full" />
        <Skeleton className="h-4 w-3/4" />
      </div>

      {children}
    </SkeletonStatus>
  );
}
