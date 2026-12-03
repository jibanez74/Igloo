import { RefreshCw, RotateCcw, Search } from "lucide-react";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import type { useMusicMatchActions } from "@/hooks/useMusicMatchActions";

type MusicMatchMenuItemsProps = {
  actions: ReturnType<typeof useMusicMatchActions>;
  /** The provider an admin fixed the match on; null while it is automatic. */
  locked: string | null;
  onFixMatch: () => void;
};

/**
 * The admin "More options" entries an album and an artist share: Fix match
 * opens the picker, Refresh metadata looks the entity up again, and Reset to
 * automatic, shown only for a fixed match, unlocks it.
 */
export default function MusicMatchMenuItems({
  actions,
  locked,
  onFixMatch,
}: MusicMatchMenuItemsProps) {
  return (
    <>
      <DropdownMenuItem onClick={onFixMatch}>
        <Search className="mr-2 size-4" aria-hidden="true" />
        Fix Match…
      </DropdownMenuItem>
      <DropdownMenuItem
        onClick={() => actions.refresh.mutate()}
        disabled={actions.refresh.isPending}
      >
        <RefreshCw className="mr-2 size-4" aria-hidden="true" />
        Refresh Metadata
      </DropdownMenuItem>
      {locked && (
        <DropdownMenuItem
          onClick={() => actions.reset.mutate()}
          disabled={actions.reset.isPending}
        >
          <RotateCcw className="mr-2 size-4" aria-hidden="true" />
          Reset to Automatic
        </DropdownMenuItem>
      )}
    </>
  );
}
