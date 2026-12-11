import { useState, type CSSProperties } from "react";
import { formatSpokenTime, formatTimecode } from "@/lib/format";
import {
  CARD_FOCUS_WITHIN_RING_CLASS,
  MOTION_PROGRESS_FILL_CLASS,
  MOTION_PROGRESS_THUMB_REVEAL_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";

type ProgressBarVariant =
  | "expanded"
  | "minimized"
  | "mobile"
  | "video"
  | "trailer";

type ProgressBarProps = {
  currentTime: number;
  duration: number;
  /** For the readouts only (an HLS stream's catalog length). */
  displayedDuration?: number;
  onSeek: (newTime: number) => void;
  variant: ProgressBarVariant;
  ariaLabel?: string;
  resetKey?: string | number;
};

const GROUP_LABEL = "Playback progress";

const variantStyles: Record<
  ProgressBarVariant,
  {
    container: string;
    bar: string;
    thumb: string;
    timeText: string;
    showTimes: boolean;
    timesLayout: "below" | "inline";
  }
> = (() => {
  // Every variant sits on a themed panel, so the over-media exception (§1.2)
  // does not apply to the thumbs.
  const barBase = cn("relative rounded-full bg-muted", CARD_FOCUS_WITHIN_RING_CLASS);
  const thumbBase =
    "absolute top-1/2 -translate-x-1/2 -translate-y-1/2 rounded-full bg-foreground opacity-0 group-hover:opacity-100 group-focus-within:opacity-100";
  const timeTextBase = "text-muted-foreground tabular-nums";

  const expanded = {
    container: "mb-6 w-full max-w-md",
    bar: cn("group h-2", barBase),
    thumb: cn("size-4 shadow-lg", thumbBase),
    timeText: cn("text-sm", timeTextBase),
    showTimes: true,
    timesLayout: "below" as const,
  };

  return {
    expanded,
    minimized: {
      container: "hidden max-w-md flex-1 items-center gap-3 md:flex",
      bar: cn("group h-1.5 flex-1", barBase),
      thumb: cn("size-3 shadow-md", thumbBase),
      timeText: cn("w-10 text-xs", timeTextBase),
      showTimes: true,
      timesLayout: "inline",
    },
    mobile: {
      container: "mt-2.5 md:hidden",
      bar: cn("h-1", barBase),
      thumb: "",
      timeText: cn("text-xs", timeTextBase),
      showTimes: true,
      timesLayout: "below",
    },
    video: { ...expanded, container: "mb-4 w-full" },
    trailer: {
      container: "mb-4 w-full",
      bar: cn("group h-1.5", barBase),
      thumb: cn("size-3 shadow-md", thumbBase),
      timeText: cn("text-sm", timeTextBase),
      showTimes: false,
      timesLayout: "below",
    },
  };
})();

function clampToRange(value: number, min: number, max: number) {
  if (!Number.isFinite(value)) {
    return min;
  }

  return Math.min(max, Math.max(min, value));
}

export default function ProgressBar({
  currentTime,
  duration,
  displayedDuration,
  onSeek,
  variant,
  ariaLabel = "Seek through track",
  resetKey,
}: ProgressBarProps) {
  const styles = variantStyles[variant];
  // Seeks are async, so a drag shows its pending value. Held only during a
  // pointer drag: an iOS VoiceOver adjust has no release, and holding until
  // blur froze the bar while playback went on.
  const [scrubTime, setScrubTime] = useState<number | null>(null);
  const [pointerScrubbing, setPointerScrubbing] = useState(false);
  const [prevCurrentTime, setPrevCurrentTime] = useState(currentTime);
  // Object.is: a NaN playhead must not count as a change every render.
  if (!Object.is(currentTime, prevCurrentTime)) {
    setPrevCurrentTime(currentTime);
    if (!pointerScrubbing && scrubTime !== null) setScrubTime(null);
  }
  // A pending scrub belongs to the old media (auto-advance mid-drag).
  const [prevResetKey, setPrevResetKey] = useState(resetKey);
  if (resetKey !== prevResetKey) {
    setPrevResetKey(resetKey);
    setScrubTime(null);
  }
  const safeDuration =
    Number.isFinite(duration) && duration > 0 ? duration : 0;
  const isSeekable = safeDuration > 0;
  const safeCurrentTime = isSeekable
    ? clampToRange(scrubTime ?? currentTime, 0, safeDuration)
    : 0;
  const progress = isSeekable ? (safeCurrentTime / safeDuration) * 100 : 0;
  const pageSeekStep = Math.min(30, Math.max(10, safeDuration * 0.1));
  const showThumb = Boolean(styles.thumb) && isSeekable;
  const fillClassName = cn(
    "absolute inset-y-0 left-0 rounded-full bg-primary",
    MOTION_PROGRESS_FILL_CLASS,
  );

  const seekTo = (nextTime: number) => {
    if (!isSeekable) {
      return;
    }

    onSeek(clampToRange(nextTime, 0, safeDuration));
  };

  const handleChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    if (!isSeekable) {
      return;
    }

    const nextTime = clampToRange(e.target.valueAsNumber, 0, safeDuration);
    setScrubTime(nextTime);
    onSeek(nextTime);
  };

  const clearScrub = () => {
    setPointerScrubbing(false);
    setScrubTime(null);
  };

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (!isSeekable) return;

    switch (e.key) {
      case "ArrowLeft":
      case "ArrowDown":
        e.preventDefault();
        seekTo(safeCurrentTime - 5);
        break;
      case "ArrowRight":
      case "ArrowUp":
        e.preventDefault();
        seekTo(safeCurrentTime + 5);
        break;
      case "Home":
        e.preventDefault();
        seekTo(0);
        break;
      case "End":
        e.preventDefault();
        seekTo(safeDuration);
        break;
      case "PageDown":
        e.preventDefault();
        seekTo(safeCurrentTime - pageSeekStep);
        break;
      case "PageUp":
        e.preventDefault();
        seekTo(safeCurrentTime + pageSeekStep);
        break;
    }
  };

  const slider = (
    <div
      className={cn(styles.bar, !isSeekable && "opacity-60")}
      style={{ "--progress": `${progress}%` } as CSSProperties}
    >
      <div className={cn(fillClassName, "w-(--progress)")} />
      {showThumb && (
        <div
          className={cn(
            styles.thumb,
            "left-(--progress)",
            MOTION_PROGRESS_THUMB_REVEAL_CLASS,
          )}
        />
      )}
      {/* A native range input, unlike a role="slider" div, stays operable with
         iOS VoiceOver's adjustable gestures. */}
      <input
        type="range"
        min={0}
        max={isSeekable ? safeDuration : 0}
        step={1}
        value={safeCurrentTime}
        onChange={handleChange}
        onKeyDown={handleKeyDown}
        onPointerDown={() => setPointerScrubbing(true)}
        onPointerUp={clearScrub}
        onPointerCancel={clearScrub}
        onBlur={clearScrub}
        tabIndex={isSeekable ? 0 : -1}
        className={cn(
          "absolute top-1/2 left-0 h-6 w-full -translate-y-1/2 appearance-none bg-transparent opacity-0 focus:outline-hidden",
          isSeekable ? "cursor-pointer touch-none" : "cursor-default",
        )}
        aria-label={ariaLabel}
        aria-disabled={!isSeekable}
        aria-valuetext={
          isSeekable
            ? `${formatSpokenTime(safeCurrentTime)} of ${formatSpokenTime(safeDuration)}`
            : "Seek unavailable"
        }
      />
    </div>
  );

  const labelDuration =
    displayedDuration != null &&
    Number.isFinite(displayedDuration) &&
    displayedDuration > 0
      ? displayedDuration
      : safeDuration;
  // Follows the playhead before the element can seek, and is not capped: a
  // stream can run past its catalog length.
  const readoutTime = isSeekable
    ? safeCurrentTime
    : clampToRange(currentTime, 0, Number.POSITIVE_INFINITY);
  const showHours = labelDuration >= 3600;
  const currentTimeLabel = formatTimecode(readoutTime, {
    forceHours: showHours,
  });
  const durationLabel = formatTimecode(labelDuration);

  if (styles.timesLayout === "inline") {
    return (
      <div
        className={styles.container}
        role="group"
        aria-label={GROUP_LABEL}
      >
        <span className={`${styles.timeText} text-right`} aria-hidden="true">
          {currentTimeLabel}
        </span>
        {slider}
        <span className={styles.timeText} aria-hidden="true">
          {durationLabel}
        </span>
      </div>
    );
  }

  return (
    <div
      className={styles.container}
      role="group"
      aria-label={GROUP_LABEL}
    >
      {slider}
      {styles.showTimes && (
        <div
          className={cn(
            "flex justify-between",
            variant === "mobile" ? "mt-1" : "mt-2",
            // The transport row carries the readout from `sm` up.
            variant === "video" && "sm:hidden",
          )}
        >
          <span className={styles.timeText} aria-hidden={variant !== "video"}>
            {currentTimeLabel}
          </span>
          <span className={styles.timeText} aria-hidden={variant !== "video"}>
            {durationLabel}
          </span>
        </div>
      )}
    </div>
  );
}
