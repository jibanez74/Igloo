import { Spinner } from "@/components/ui/spinner";

/** In the content area, so the sidebar and header stay put (§3.4). */
export default function RoutePending() {
  return (
    <div
      className="flex min-h-[50svh] items-center justify-center"
      role="status"
    >
      <div className="flex items-center gap-3 text-muted-foreground">
        <Spinner size="md" tone="primary" aria-hidden="true" />
        <span>Loading...</span>
      </div>
    </div>
  );
}
