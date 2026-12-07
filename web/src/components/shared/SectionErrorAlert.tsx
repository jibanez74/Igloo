import { AlertCircle } from "lucide-react";
import RetryButton from "@/components/shared/RetryButton";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";

/** `title={null}` when a page heading already names the failure. */
export default function SectionErrorAlert({
  title = "Error",
  message,
  onRetry,
}: {
  title?: string | null;
  message: string;
  onRetry?: () => void;
}) {
  return (
    <Alert className="border-destructive/25 bg-destructive/10 text-destructive">
      <AlertCircle className="size-4" aria-hidden="true" />
      {title != null && <AlertTitle>{title}</AlertTitle>}
      <AlertDescription>{message}</AlertDescription>
      {onRetry && (
        <RetryButton onRetry={onRetry} className="col-start-2 justify-self-start" />
      )}
    </Alert>
  );
}
