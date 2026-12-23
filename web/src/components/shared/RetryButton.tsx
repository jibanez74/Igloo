import type { Ref } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/** Underlined at rest: in an alert's text, colour alone is not a control. */
export default function RetryButton({ onRetry, className, ref }: {
  onRetry: () => void;
  className?: string;
  ref?: Ref<HTMLButtonElement>;
}) {
  return (
    <Button
      ref={ref}
      variant="link"
      size="inline"
      onClick={onRetry}
      className={cn("mt-2 underline", className)}
    >
      Try again
    </Button>
  );
}
