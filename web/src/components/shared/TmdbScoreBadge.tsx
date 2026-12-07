import type { ComponentProps } from "react";
import { Badge } from "@/components/ui/badge";

type TmdbScoreBadgeProps = Omit<ComponentProps<"span">, "children"> & {
  score: number;
  size?: "default" | "sm";
  variant?: "over-media" | "over-poster";
};

/** A caller whose label already speaks the score passes `aria-hidden`. */
export default function TmdbScoreBadge({
  score,
  size = "default",
  variant = "over-media",
  className,
  ...props
}: TmdbScoreBadgeProps) {
  return (
    <Badge
      variant={variant}
      size={size === "sm" ? "sm" : "lg"}
      className={className}
      {...props}
    >
      <span className="sr-only">
        {`TMDB user score: ${score.toFixed(1)} out of 10`}
      </span>
      <span aria-hidden="true" className="text-white/70">
        TMDB
      </span>
      <span aria-hidden="true" className="font-semibold">
        {score.toFixed(1)}
      </span>
    </Badge>
  );
}
