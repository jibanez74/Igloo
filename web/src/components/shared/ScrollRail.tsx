import {
  useEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { Slot } from "radix-ui";
import { Button } from "@/components/ui/button";
import { usePrefersCoarsePointer } from "@/hooks/use-coarse-pointer";
import {
  SCROLL_RAIL_ARROW_CLASS,
  SCROLL_RAIL_BLEED_CLASS,
  SCROLL_RAIL_EDGE_CLASS,
  SCROLL_RAIL_SCROLLER_CLASS,
} from "@/lib/constants";
import { getPrefersReducedMotion } from "@/lib/motion";
import { cn } from "@/lib/utils";

type ScrollRailProps = {
  label: string;
  /** Makes the child the scroller, so a `<ul>` keeps its list role. */
  asChild?: boolean;
  className?: string;
  /** Mirrors the scroller's `pb-*`, so the fades never cover the scrollbar. */
  edgeInsetClassName?: string;
  children: ReactNode;
};

type ScrollEdges = { start: boolean; end: boolean };

const SCROLL_PAGE_FRACTION = 0.8;
// Sub-pixel scroll positions would otherwise flicker an edge on and off.
const EDGE_TOLERANCE_PX = 1;

/** Re-measured on scroll, resize and child changes, so late items show. */
function useScrollEdges(ref: RefObject<HTMLElement | null>): ScrollEdges {
  const [edges, setEdges] = useState<ScrollEdges>({ start: false, end: false });

  useEffect(() => {
    const el = ref.current;
    if (!el) return;

    const measure = () => {
      const start = el.scrollLeft > EDGE_TOLERANCE_PX;
      const end =
        el.scrollLeft + el.clientWidth < el.scrollWidth - EDGE_TOLERANCE_PX;
      setEdges(prev =>
        prev.start === start && prev.end === end ? prev : { start, end },
      );
    };

    measure();

    const resizeObserver = new ResizeObserver(measure);
    resizeObserver.observe(el);
    for (const child of el.children) {
      resizeObserver.observe(child);
    }
    // Appending an item grows scrollWidth without resizing the scroller or
    // any item already observed, so the child list is watched on its own.
    const childListObserver = new MutationObserver(mutations => {
      for (const mutation of mutations) {
        for (const node of mutation.addedNodes) {
          if (node instanceof Element) resizeObserver.observe(node);
        }
        for (const node of mutation.removedNodes) {
          if (node instanceof Element) resizeObserver.unobserve(node);
        }
      }
      measure();
    });
    childListObserver.observe(el, { childList: true });
    el.addEventListener("scroll", measure, { passive: true });
    window.addEventListener("resize", measure);

    return () => {
      resizeObserver.disconnect();
      childListObserver.disconnect();
      el.removeEventListener("scroll", measure);
      window.removeEventListener("resize", measure);
    };
  }, [ref]);

  return edges;
}

/**
 * No arrows on touch-first devices. The exhausted arrow stays rendered as
 * `aria-disabled`, so a keyboard user paging to the end keeps focus.
 */
export default function ScrollRail({
  label,
  asChild = false,
  className,
  edgeInsetClassName = "bottom-4",
  children,
}: ScrollRailProps) {
  // With `asChild` the Slot hands this the child; the edge math only needs an
  // HTMLElement.
  const scrollerRef = useRef<HTMLDivElement | null>(null);
  const { start, end } = useScrollEdges(scrollerRef);
  const coarsePointer = usePrefersCoarsePointer();
  const Scroller = asChild ? Slot.Root : "div";
  const overflows = start || end;
  const showArrows = overflows && !coarsePointer;

  const scrollByPage = (direction: -1 | 1, enabled: boolean) => {
    const el = scrollerRef.current;
    if (!el || !enabled) return;
    el.scrollBy({
      left: direction * el.clientWidth * SCROLL_PAGE_FRACTION,
      behavior: getPrefersReducedMotion() ? "auto" : "smooth",
    });
  };

  const renderEdge = (side: "start" | "end") => {
    const canScroll = side === "start" ? start : end;
    if (!canScroll && !showArrows) return null;
    const Icon = side === "start" ? ChevronLeft : ChevronRight;
    const direction = side === "start" ? "left" : "right";

    return (
      <div
        data-rail-edge={side}
        data-overflow={canScroll || undefined}
        className={cn(
          SCROLL_RAIL_EDGE_CLASS,
          edgeInsetClassName,
          side === "start"
            ? "left-0 justify-start pl-1"
            : "right-0 justify-end pr-1",
          canScroll && (side === "start" ? "bg-linear-to-r" : "bg-linear-to-l"),
        )}
      >
        {showArrows && (
          <Button
            type="button"
            variant="outline"
            size="icon-sm"
            // The arrow's reveal over the artwork (opacity on hover and
            // focus) and its round shadowed shape; restyled with the rails.
            // eslint-disable-next-line no-restricted-syntax
            className={SCROLL_RAIL_ARROW_CLASS}
            aria-label={`Scroll ${label} ${direction}`}
            aria-disabled={!canScroll || undefined}
            onClick={() => scrollByPage(side === "start" ? -1 : 1, canScroll)}
          >
            <Icon aria-hidden="true" />
          </Button>
        )}
      </div>
    );
  };

  return (
    <div className={SCROLL_RAIL_BLEED_CLASS}>
      <Scroller
        ref={scrollerRef}
        className={cn(SCROLL_RAIL_SCROLLER_CLASS, className)}
      >
        {children}
      </Scroller>
      {renderEdge("start")}
      {renderEdge("end")}
    </div>
  );
}
