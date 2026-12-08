import { useRef } from "react";
import { RotateCcw, Save } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { useFocusHandoff } from "@/hooks/useFocusHandoff";
import { cn } from "@/lib/utils";
import {
  MOTION_MICRO_COLORS_CLASS,
} from "@/lib/constants";

type SaveBarTone = "neutral" | "error" | "success";

type SettingsSaveBarProps = {
  title: string;
  isDirty: boolean;
  statusMessage: string;
  statusTone?: SaveBarTone;
  statusId?: string;
  onReset: () => void;
  resetLabel?: string;
  resetDisabled?: boolean;
  saveLabel?: string;
  savingLabel?: string;
  saveDisabled?: boolean;
  isPending: boolean;
  stickyClassName?: string;
  embedded?: boolean;
  className?: string;
};

const TONE_CLASS: Record<SaveBarTone, string> = {
  neutral: "text-muted-foreground",
  error: "text-destructive",
  success: "text-success",
};

const CLEAN_STATUS = "No unsaved changes";

/**
 * Always rendered, sticky only while dirty (§3.7). Save and Reset disable
 * themselves while focused, so focus moves to the status line and returns if
 * the save failed.
 */
export default function SettingsSaveBar({
  title,
  isDirty,
  statusMessage,
  statusTone = "neutral",
  statusId,
  onReset,
  resetLabel = "Reset",
  resetDisabled,
  saveLabel = "Save settings",
  savingLabel = "Saving...",
  saveDisabled,
  isPending,
  stickyClassName,
  embedded = false,
  className,
}: SettingsSaveBarProps) {
  // A message outlives its edit, so only a neutral, clean bar is idle.
  const resolvedStatus =
    isDirty || statusTone !== "neutral" ? statusMessage : CLEAN_STATUS;
  const actionsDisabled = !isDirty || isPending;
  const actionsRef = useRef<HTMLDivElement | null>(null);
  const statusRef = useRef<HTMLParagraphElement | null>(null);
  useFocusHandoff(actionsRef, statusRef, { returns: true });

  return (
    <div
      data-dirty={isDirty || undefined}
      className={cn(
        "flex items-center justify-between gap-3 bg-card p-3 sm:gap-4 sm:p-4",
        embedded
          ? "border-t border-border/50 bg-transparent px-6 pb-0 sm:px-6 sm:pb-0"
          : "rounded-lg border border-border/50 shadow-lg shadow-black/10",
        isDirty && stickyClassName && cn("sticky z-10", stickyClassName),
        className,
      )}
    >
      <div className="min-w-0 flex-1">
        <p className="hidden truncate text-sm font-medium text-foreground sm:block">
          {title}
        </p>
        <p
          ref={statusRef}
          id={statusId}
          // Focusable only from script, and un-ringed (§1.7).
          tabIndex={-1}
          className={cn(
            MOTION_MICRO_COLORS_CLASS,
            "line-clamp-2 text-xs outline-hidden sm:mt-1 sm:line-clamp-none sm:text-sm",
            TONE_CLASS[statusTone],
          )}
          aria-live="polite"
        >
          {resolvedStatus}
        </p>
      </div>
      <div ref={actionsRef} className="flex shrink-0 items-center gap-2">
        <Button
          type="button"
          variant="outline"
          onClick={onReset}
          disabled={resetDisabled ?? actionsDisabled}
          className="px-3 sm:px-4"
        >
          <RotateCcw className="size-4" aria-hidden="true" />
          <span className="sr-only sm:not-sr-only">{resetLabel}</span>
        </Button>
        <Button
          type="submit"
          variant="accent"
          disabled={saveDisabled ?? actionsDisabled}
        >
          {isPending ? (
            <Spinner aria-hidden="true" />
          ) : (
            <Save className="size-4" aria-hidden="true" />
          )}
          {isPending ? savingLabel : saveLabel}
        </Button>
      </div>
    </div>
  );
}
