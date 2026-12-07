import { BRAND_MARK_GLYPH_VIEWBOX, BRAND_MARK_PATH } from "@/lib/brand-mark";
import { cn } from "@/lib/utils";

type BrandMarkProps = {
  className?: string;
};

/** Drawn in `currentColor` with transparent cut-outs; decorative. */
export default function BrandMark({ className }: BrandMarkProps) {
  return (
    <svg
      viewBox={BRAND_MARK_GLYPH_VIEWBOX}
      aria-hidden="true"
      focusable="false"
      className={cn("shrink-0", className)}
    >
      <path d={BRAND_MARK_PATH} fill="currentColor" fillRule="evenodd" />
    </svg>
  );
}
