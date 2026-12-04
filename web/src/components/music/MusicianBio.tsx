import { useId, useLayoutEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

type MusicianBioProps = {
  /** The biography, whose paragraphs are separated by blank lines. */
  text: string;
};

/**
 * A musician's biography, clamped to four lines with a "Show more" button
 * when it is longer. The clamp only hides the overflow, so a screen reader
 * reads the whole text either way; the button says whether it is expanded and
 * which text it controls.
 */
export default function MusicianBio({ text }: MusicianBioProps) {
  const id = useId();
  const textRef = useRef<HTMLParagraphElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [overflows, setOverflows] = useState(false);

  // Measured while clamped, as the width changes: an expanded text never
  // overflows, and its button must stay to collapse it again.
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
