import { RefreshCw, RotateCcw, Search } from "lucide-react";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import type { useMusicMatchActions } from "@/hooks/useMusicMatchActions";

type MusicMatchMenuItemsProps = {
  actions: ReturnType<typeof useMusicMatchActions>;
  locked: string | null;
  onFixMatch: () => void;
};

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
