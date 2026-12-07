import { Spinner } from "@/components/ui/spinner";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";

type InfiniteListFooterProps = {
  isFetchingNextPage: boolean;
  loadMoreError: string | null;
  onRetry: () => void;
};

/** A failed page never looks like the end of the list. */
export default function InfiniteListFooter({
  isFetchingNextPage,
  loadMoreError,
  onRetry,
}: InfiniteListFooterProps) {
  if (isFetchingNextPage) {
    return (
      <div className="flex justify-center py-4">
        <Spinner size="lg" tone="primary" />
      </div>
    );
  }

  if (loadMoreError) {
    return (
      <div className="p-4">
        <LoadErrorAlert message={loadMoreError} onRetry={onRetry} />
      </div>
    );
  }

  return null;
}
