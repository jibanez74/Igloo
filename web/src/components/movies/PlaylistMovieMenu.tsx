import { useRef, type RefObject } from "react";
import { MoreVertical, Trash2 } from "lucide-react";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { focusDialogRestoreTarget } from "@/hooks/useDialogFocusRestore";
import { FOCUS_VISIBLE_RING_CLASS, FORCED_COLORS_EDGE_CLASS, MOTION_MICRO_COLORS_CLASS } from "@/lib/constants";
import { cn } from "@/lib/utils";

type PlaylistMovieMenuProps = {
  movieTitle: string;
  onRemove: () => void;
  disabled?: boolean;
  fallbackFocusRef?: RefObject<HTMLElement | null>;
};

export default function PlaylistMovieMenu({
  movieTitle,
  onRemove,
  disabled = false,
  fallbackFocusRef,
}: PlaylistMovieMenuProps) {
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        {/* eslint-disable-next-line no-restricted-syntax -- a control over a
            poster keeps the literal black-and-white over-media look (§1.2). */}
        <button
          type="button"
          ref={triggerRef}
          disabled={disabled}
          aria-label={`More actions for ${movieTitle}`}
          className={cn(
            "flex size-9 items-center justify-center rounded-full bg-black/60 text-white shadow-md hover:bg-black/80 disabled:opacity-50",
            FORCED_COLORS_EDGE_CLASS,
            FOCUS_VISIBLE_RING_CLASS,
            MOTION_MICRO_COLORS_CLASS,
          )}
        >
          <MoreVertical className="size-4" aria-hidden="true" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        // The trigger is disabled or unmounted by the removal: use the heading.
        onCloseAutoFocus={event => {
          event.preventDefault();
          const trigger = triggerRef.current;
          focusDialogRestoreTarget(trigger?.disabled ? null : trigger, fallbackFocusRef?.current);
        }}
      >
        <DropdownMenuItem onSelect={onRemove} variant="destructive">
          <Trash2 className="size-4" aria-hidden="true" />
          Remove from Playlist
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
