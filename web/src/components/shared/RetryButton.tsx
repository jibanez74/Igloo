import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/** Underlined at rest: in an alert's text, colour alone is not a control. */
export default function RetryButton({ onRetry, busy, className }: {
  onRetry: () => void;
  /** A retry is under way: the press is refused, and the button keeps focus. */
  busy?: boolean;
  className?: string;
}) {
  return (
    <Button
      variant="link"
      size="inline"
      aria-busy={busy || undefined}
      aria-disabled={busy || undefined}
      onClick={busy ? undefined : onRetry}
      className={cn("mt-2 underline", className)}
    >
      Try again
    </Button>
  );
}
