import type { Ref } from "react";
import type { FetchStatus } from "@tanstack/react-query";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import { apiErrorMessage } from "@/lib/is-api-failure";

type RefreshErrorAlertProps = {
  isRefetchError: boolean;
  fetchStatus: FetchStatus;
  error: unknown;
  /** Said unless the server's own words are fit to show. */
  fallback: string;
  onRetry: () => void;
  /** Try again goes with the message, so the page says where focus goes (§1.7). */
  ref: Ref<HTMLDivElement>;
};

/** Above the rows of an infinite list, which stay when their refresh fails (§3.4). */
export default function RefreshErrorAlert({
  isRefetchError,
  fetchStatus,
  error,
  fallback,
  onRetry,
  ref,
}: RefreshErrorAlertProps) {
  // Until a refresh ends the error can still be a failed page's.
  if (!isRefetchError || fetchStatus !== "idle") return null;
  return (
    <div ref={ref} className="mb-4">
      <LoadErrorAlert message={apiErrorMessage(error, fallback)} onRetry={onRetry} />
    </div>
  );
}
