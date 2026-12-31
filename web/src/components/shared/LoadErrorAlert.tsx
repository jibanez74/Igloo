import type { Ref } from "react";
import RetryButton from "@/components/shared/RetryButton";

export default function LoadErrorAlert({ message, onRetry, ref }: {
  message: string;
  onRetry: () => void;
  ref?: Ref<HTMLDivElement>;
}) {
  return (
    <div
      ref={ref}
      className="rounded-lg border border-destructive/25 bg-destructive/10 px-4 py-3 text-sm text-destructive"
      role="alert"
    >
      <p>{message}</p>
      <RetryButton onRetry={onRetry} />
    </div>
  );
}
