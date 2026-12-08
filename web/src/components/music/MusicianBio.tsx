import { useId, useLayoutEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

type MusicianBioProps = {
  text: string;
};

/** The clamp only hides overflow, so a screen reader reads it all anyway. */
export default function MusicianBio({ text }: MusicianBioProps) {
  const id = useId();
  const textRef = useRef<HTMLParagraphElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [overflows, setOverflows] = useState(false);

  // Measured while clamped: expanded text never overflows, and its button must
  // stay to collapse it.
  useLayoutEffect(() => {
    const element = textRef.current;
    if (!element || expanded) return;
    const measure = () => setOverflows(element.scrollHeight > element.clientHeight + 1);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [expanded, text]);

  return (
    <div className="mt-3 lg:max-w-2xl">
      <p
        id={id}
        ref={textRef}
        data-slot="musician-bio"
        className={cn(
          "text-sm whitespace-pre-line text-muted-foreground sm:text-base",
          !expanded && "line-clamp-4",
        )}
      >
        {text}
      </p>
      {(overflows || expanded) && (
        <Button
          type="button"
          variant="link"
          size="inline"
          className="mt-1"
          aria-expanded={expanded}
          aria-controls={id}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "Show less" : "Show more"}
        </Button>
      )}
    </div>
  );
}
