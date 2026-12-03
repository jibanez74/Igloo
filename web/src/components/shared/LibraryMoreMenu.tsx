import { useState, type ReactNode, type RefObject } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { MoreHorizontal, Plus, RefreshCw } from "lucide-react";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Spinner } from "@/components/ui/spinner";
import { Tooltip } from "@/components/ui/tooltip";
import {
  FOCUS_VISIBLE_RING_CLASS,
  MOTION_MICRO_CONTROL_CLASS,
} from "@/lib/constants";
import { refreshLibraryWithToasts, type Library } from "@/lib/library-cache";
import { cn } from "@/lib/utils";

type LibraryMoreMenuProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Exposed so a dialog opened from the menu can return focus to the trigger. */
  triggerRef?: RefObject<HTMLButtonElement | null>;
  children: ReactNode;
};

// The "More options" dropdown beside a library page's stats. The page decides
// what goes in it; every page has at least RefreshLibraryMenuItem.
export default function LibraryMoreMenu({
  open,
  onOpenChange,
  triggerRef,
  children,
}: LibraryMoreMenuProps) {
  return (
    <DropdownMenu open={open} onOpenChange={onOpenChange}>
      <DropdownMenuTrigger
        ref={triggerRef}
        className={cn(
          "inline-flex items-center justify-center rounded-full p-2 text-muted-foreground hover:bg-muted hover:text-foreground",
          MOTION_MICRO_CONTROL_CLASS,
          FOCUS_VISIBLE_RING_CLASS,
        )}
        aria-label="More options"
      >
        <MoreHorizontal className="size-5" aria-hidden="true" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

type RefreshLibraryMenuItemProps = {
  library: Library;
  /** Called once the refresh settles, so the owning menu can close. */
  onSettled: () => void;
};

export function RefreshLibraryMenuItem({
  library,
  onSettled,
}: RefreshLibraryMenuItemProps) {
  const queryClient = useQueryClient();
  const [refreshingLibrary, setRefreshingLibrary] = useState(false);

  const handleRefreshLibrary = async () => {
    if (refreshingLibrary) return;

    setRefreshingLibrary(true);
    await refreshLibraryWithToasts(queryClient, library);
    // refreshLibraryWithToasts owns the try/catch and never throws, precisely so
    // this reset can be plain sequential code (see its doc comment).
    // react-doctor-disable-next-line react-doctor/no-loading-flag-reset-outside-finally
    setRefreshingLibrary(false);
    onSettled();
  };

  return (
    <DropdownMenuItem
      disabled={refreshingLibrary}
      onSelect={event => {
        // Keep the menu open while the async refresh runs so the
        // spinner/disabled state stays perceivable; it closes when the
        // refresh settles (see handleRefreshLibrary).
        event.preventDefault();
        if (refreshingLibrary) return;
        void handleRefreshLibrary();
      }}
    >
      {refreshingLibrary ? (
        <Spinner tone="primary" className="mr-2" />
      ) : (
        <RefreshCw className="mr-2 size-4" aria-hidden="true" />
      )}
      Refresh Library
    </DropdownMenuItem>
  );
}

type RequestMediaMenuItemProps = {
  /** "Request Album" — also the item's accessible name while it is enabled. */
  label: string;
  /**
   * Names the search in the reason a disabled item gives: its provider, or
   * "Album" for Request Album, which MusicBrainz or Spotify can answer.
   */
  provider: "TMDB" | "Spotify" | "Album";
  available: boolean;
  statusLoading: boolean;
  onSelect: () => void;
};

/**
 * "Request Album" / "Request Movie": the menu item that asks an admin for
 * something the library does not have. It is disabled until the provider's
 * status says the search works, and it says why in three places a reader might
 * look — the accessible name, the tooltip, and an sr-only tail — because a
 * disabled menu item otherwise announces nothing but its label.
 *
 * Disabled means `aria-disabled` and a guarded `onSelect`, not Radix's
 * `disabled`: that one takes the item out of the arrow-key order and gives it
 * `pointer-events: none`, so neither focus nor hover could ever show the
 * tooltip.
 *
 * The page owns the status query rather than this item: mounted inside the
 * dropdown, the fetch would not start until the menu opened.
 */
export function RequestMediaMenuItem({
  label,
  provider,
  available,
  statusLoading,
  onSelect,
}: RequestMediaMenuItemProps) {
  const disabled = statusLoading || !available;
  const reason = statusLoading
    ? `${provider} search status is still loading.`
    : `${provider} search is unavailable on this server.`;

  // The reason is already in the name, so the tooltip only shows it. It sits
  // beside the menu: above, it would cover the items over this one. It stays
  // mounted, switched off once the item is available, so a status that answers
  // while the item has focus does not remount the item and drop that focus.
  return (
    <Tooltip label={reason} side="left" disabled={!disabled}>
      <DropdownMenuItem
        aria-disabled={disabled || undefined}
        aria-label={disabled ? `${label} unavailable. ${reason}` : label}
        onSelect={event => {
          if (disabled) {
            event.preventDefault();
            return;
          }
          onSelect();
        }}
      >
        <Plus className="mr-2 size-4" aria-hidden="true" />
        {label}
        {disabled && <span className="sr-only"> {reason}</span>}
      </DropdownMenuItem>
    </Tooltip>
  );
}
