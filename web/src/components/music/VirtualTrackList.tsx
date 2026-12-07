import { useEffect, type CSSProperties, type ReactNode } from "react";
import { useWindowVirtualizer, type Virtualizer } from "@tanstack/react-virtual";
import { useWindowScrollMargin } from "@/hooks/useWindowScrollMargin";
import { VIRTUAL_LIST_TRACK_HEIGHT } from "@/lib/constants";
import { cn } from "@/lib/utils";

const ROW_DIVIDER_CLASS = "border-b border-border/30";

type VirtualTrackListProps = {
  count: number;
  label: string;
  setSize: number;
  positionOf?: (index: number) => number | null;
  estimateSize?: (index: number) => number;
  getItemKey?: (index: number) => string | number;
  divided?: boolean;
  renderRow: (index: number) => ReactNode;
  onChange?: (virtualizer: Virtualizer<Window, Element>) => void;
  className?: string;
  footer?: ReactNode;
};

const trackRowHeight = () => VIRTUAL_LIST_TRACK_HEIGHT;
const ownPosition = (index: number) => index + 1;

/**
 * Only a window of rows exists, so each row says where it sits in the whole
 * list. Explicit roles: Tailwind's preflight drops <ul> semantics in Safari.
 */
export default function VirtualTrackList({
  count,
  label,
  setSize,
  positionOf = ownPosition,
  estimateSize = trackRowHeight,
  getItemKey,
  divided = false,
  renderRow,
  onChange,
  className,
  footer,
}: VirtualTrackListProps) {
  // The virtualizer is a mutable object read during render, which the React
  // Compiler would cache stale.
  "use no memo";

  const { listRef, scrollMargin } = useWindowScrollMargin();
  const hasDivider = (index: number) => divided && index < count - 1;

  const virtualizer = useWindowVirtualizer({
    count,
    estimateSize: (index) => estimateSize(index) + (hasDivider(index) ? 1 : 0),
    getItemKey,
    overscan: 5,
    scrollMargin,
    onChange,
  });

  useEffect(() => {
    virtualizer.measure();
  }, [count, scrollMargin, virtualizer]);

  return (
    <div ref={listRef} className={className}>
      {/* react-doctor-disable-next-line react-doctor/prefer-tag-over-role */}
      <div
        role="list"
        aria-label={label}
        className="relative h-(--list-height) w-full"
        style={
          {
            "--list-height": `${virtualizer.getTotalSize()}px`,
          } as CSSProperties
        }
      >
        {virtualizer.getVirtualItems().map((virtualRow) => {
          const position = positionOf(virtualRow.index);

          return (
            <div
              key={virtualRow.key}
              role={position === null ? "presentation" : "listitem"}
              aria-posinset={position ?? undefined}
              aria-setsize={position === null ? undefined : setSize}
              className={cn(
                "absolute top-0 left-0 h-(--row-height) w-full translate-y-(--row-y)",
                hasDivider(virtualRow.index) && ROW_DIVIDER_CLASS,
              )}
              style={
                {
                  "--row-height": `${virtualRow.size}px`,
                  "--row-y": `${virtualRow.start - scrollMargin}px`,
                } as CSSProperties
              }
            >
              {renderRow(virtualRow.index)}
            </div>
          );
        })}
      </div>

      {footer}
    </div>
  );
}
