import { lazy, Suspense } from "react";
import { createFileRoute, redirect } from "@tanstack/react-router";
import { routeHead } from "@/lib/route-head";

// Vite drops the import in production; the route stays so the generated
// route tree is the same in every mode.
const Gallery = import.meta.env.DEV
  ? lazy(() => import("@/components/gallery/Gallery"))
  : null;

const GALLERY_HEAD = routeHead("Component gallery");

type GallerySearch = {
  open?: string;
  section?: string;
};

export const Route = createFileRoute("/gallery")({
  head: () => GALLERY_HEAD,
  validateSearch: (search: Record<string, unknown>): GallerySearch => ({
    open: typeof search.open === "string" ? search.open : undefined,
    section: typeof search.section === "string" ? search.section : undefined,
  }),
  beforeLoad: () => {
    if (!Gallery) throw redirect({ to: "/" });
  },
  component: GalleryRoute,
});

function GalleryRoute() {
  const { open, section } = Route.useSearch();

  if (!Gallery) return null;

  return (
    <Suspense fallback={null}>
      <Gallery open={open} section={section} />
    </Suspense>
  );
}
