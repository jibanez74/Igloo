import GalleryOverlayStage from "@/components/gallery/GalleryOverlays";
import GalleryPrimitives from "@/components/gallery/GalleryPrimitives";

type GalleryProps = {
  open?: string;
  /**
   * The screenshot spec shoots each section alone: its position changes a few
   * anti-aliased pixels.
   */
  section?: string;
};

/**
 * Development only: CI greps the production bundle for the
 * `igloo-ui-gallery` marker below.
 */
export default function Gallery({ open, section }: GalleryProps) {
  return (
    <main
      data-gallery-root="igloo-ui-gallery"
      className="min-h-svh bg-card text-foreground"
    >
      {open ? (
        <GalleryOverlayStage name={open} />
      ) : (
        <div className="mx-auto flex max-w-5xl flex-col gap-6 p-6">
          <h1 className="text-2xl font-semibold tracking-tight text-foreground">
            Component gallery
          </h1>
          <GalleryPrimitives only={section} />
        </div>
      )}
    </main>
  );
}
