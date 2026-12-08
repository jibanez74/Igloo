import type { ReactNode } from "react";
import { Clock, type LucideIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { formatDuration } from "@/lib/format";

export default function MusicStatList({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}) {
  return (
    <ul
      className="mt-4 flex list-none flex-wrap items-center justify-center gap-2 sm:gap-3 lg:justify-start"
      aria-label={label}
    >
      {children}
    </ul>
  );
}

export function MusicStatChip({
  icon: Icon,
  children,
}: {
  icon: LucideIcon;
  children: ReactNode;
}) {
  return (
    <li>
      <Badge variant="muted" size="lg" className="gap-1.5 py-1.5 font-normal">
        <Icon className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        {children}
      </Badge>
    </li>
  );
}

/** `aria-label` does not reliably name a `<time>` (§1.7). */
export function MusicDurationChip({ ms }: { ms: number }) {
  const duration = formatDuration(ms);

  return (
    <MusicStatChip icon={Clock}>
      <span className="sr-only">Total duration {duration}</span>
      <time dateTime={`PT${Math.round(ms / 1000)}S`} aria-hidden="true">
        {duration}
      </time>
    </MusicStatChip>
  );
}
