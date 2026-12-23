import type { Ref } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

/** Underlined at rest: in an alert's text, colour alone is not a control. */
export default function RetryButton({ onRetry, className, ref, children = "Try again" }: {
  onRetry: () => void;
  className?: string;
  ref?: Ref<HTMLButtonElement>;
  /** Only where a retry cannot help and the control does something else. */
  children?: string;
}) {
  return (
    <Button
      ref={ref}
      variant="link"
      size="inline"
      onClick={onRetry}
      className={cn("mt-2 underline", className)}
    >
      {children}
    </Button>
  );
}
