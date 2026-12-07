import type { LucideIcon } from "lucide-react";
import { cn } from "@/lib/utils";

type LibraryEmptyStateProps = {
  icon: LucideIcon;
  message: string;
  className?: string;
};

export default function LibraryEmptyState({
  icon: Icon,
  message,
  className,
}: LibraryEmptyStateProps) {
  return (
    <div className={cn("py-12 text-center text-muted-foreground", className)}>
      <Icon className="mx-auto mb-4 size-10 opacity-50" aria-hidden="true" />
      <p>{message}</p>
    </div>
  );
}
