import { createFileRoute } from "@tanstack/react-router";
import MediaNotFound from "@/components/shared/MediaNotFound";
import { routeHead } from "@/lib/route-head";

const NOT_FOUND_HEAD = routeHead("Page not found");

export const Route = createFileRoute("/_auth/_session/$")({
  head: () => NOT_FOUND_HEAD,
  component: NotFoundPage,
});

function NotFoundPage() {
  return (
    <MediaNotFound
      heading="Page not found"
      message="There is no page at this address."
      back="home"
    />
  );
}
