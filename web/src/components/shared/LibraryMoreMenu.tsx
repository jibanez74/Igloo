import { useState, type ReactNode, type RefObject } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { MoreHorizontal, Plus, RefreshCw } from "lucide-react";
import { useOpeningStamp } from "@/hooks/useOpeningStamp";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Spinner } from "@/components/ui/spinner";
import { Tooltip } from "@/components/ui/tooltip";
import { FOCUS_VISIBLE_RING_CLASS, FORCED_COLORS_EDGE_CLASS, MOTION_MICRO_CONTROL_CLASS } from "@/lib/constants";
import { refreshLibraryWithToasts, type Library } from "@/lib/library-cache";
import { cn } from "@/lib/utils";

type LibraryMoreMenuProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  triggerRef?: RefObject<HTMLButtonElement | null>;
  children: ReactNode;
};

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
          FORCED_COLORS_EDGE_CLASS,
          FOCUS_VISIBLE_RING_CLASS,
        )}
        aria-label="More options"
      >
        <MoreHorizontal className="size-5" aria-hidden="true" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">{children}</DropdownMenuContent>
    </DropdownMenu>
  );
}

type RefreshLibraryMenuItemProps = {
  library: Library;
  menuOpen: boolean;
  onSettled: () => void;
};

export function RefreshLibraryMenuItem({
  library,
  menuOpen,
  onSettled,
}: RefreshLibraryMenuItemProps) {
  const queryClient = useQueryClient();
  const [refreshingLibrary, setRefreshingLibrary] = useState(false);
  const stampOpening = useOpeningStamp(menuOpen);

  const handleRefreshLibrary = async () => {
    if (refreshingLibrary) return;

    setRefreshingLibrary(true);
    const isSameOpening = stampOpening();
    await refreshLibraryWithToasts(queryClient, library);
    // refreshLibraryWithToasts owns the try/catch and never throws, precisely so
    // this reset can be plain sequential code (see its doc comment).
    // react-doctor-disable-next-line react-doctor/no-loading-flag-reset-outside-finally
    setRefreshingLibrary(false);
    if (isSameOpening()) onSettled();
  };
  return (
    <DropdownMenuItem
      disabled={refreshingLibrary}
      onSelect={event => {
        // Stays open so the pending state is perceivable; closes on settle.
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
  label: string;
  provider: "TMDB" | "Spotify" | "Album";
  available: boolean;
  statusLoading: boolean;
  onSelect: () => void;
};

/**
 * Disabled as `aria-disabled` plus a guarded `onSelect`, not Radix's
 * `disabled`, which drops it from the arrow-key order and hover, so the
 * tooltip could never show. The page owns the status query: inside the
 * dropdown the fetch would wait for the menu to open.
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

  // Beside the menu, not above it, where it would cover the items. Kept mounted
  // so a status that lands while the item has focus does not drop it.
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
