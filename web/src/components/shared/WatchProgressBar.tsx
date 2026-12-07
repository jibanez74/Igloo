import type { CSSProperties } from "react";
import { watchProgressPercent } from "@/lib/format";
import { cn } from "@/lib/utils";

type WatchProgressBarProps = {
  progressSec: number;
  durationSec: number;
  trackClassName?: string;
  className?: string;
  fillClassName?: string;
};

/** Decorative: callers pair it with text carrying the same information. */
export default function WatchProgressBar({
  progressSec,
  durationSec,
  trackClassName = "bg-muted",
  className,
  fillClassName = "rounded-full",
}: WatchProgressBarProps) {
  const progressPct = watchProgressPercent(progressSec, durationSec);

  return (
    <div
      className={cn(
        "h-1 w-full overflow-hidden rounded-full",
        trackClassName,
        className,
      )}
      aria-hidden="true"
    >
      <div
        className={cn("h-full w-(--progress) bg-primary", fillClassName)}
        style={{ "--progress": `${progressPct}%` } as CSSProperties}
      />
    </div>
  );
}
