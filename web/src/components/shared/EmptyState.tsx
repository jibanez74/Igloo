import type { ComponentType, ReactNode } from "react";
import type { LucideProps } from "lucide-react";
import { cn } from "@/lib/utils";

type EmptyStateProps = {
  icon: ComponentType<LucideProps>;
  title: string;
  description?: ReactNode;
  bordered?: boolean;
  className?: string;
};

export default function EmptyState({
  icon: Icon,
  title,
  description,
  bordered = false,
  className,
}: EmptyStateProps) {
  return (
    <div
      className={cn(
        "flex flex-col items-center justify-center py-12 text-center sm:py-16",
        bordered && "rounded-xl border border-primary/10 bg-muted/30",
        className,
      )}
    >
      <div className="mb-5 flex size-20 items-center justify-center rounded-full bg-linear-to-br from-muted via-muted to-primary/30 shadow-lg shadow-primary/5 sm:size-24">
        <Icon className="size-8 text-primary/40 sm:size-10" aria-hidden="true" />
      </div>
      <h3 className="mb-2 text-xl font-semibold text-foreground">{title}</h3>
      {description && <p className="max-w-sm text-muted-foreground">{description}</p>}
    </div>
  );
}
