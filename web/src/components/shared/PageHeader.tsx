import type { ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { MOTION_SECTION_ENTER_CLASS } from "@/lib/constants";
import { cn } from "@/lib/utils";

type PageHeaderProps = {
  icon: LucideIcon;
  title: ReactNode;
  description?: ReactNode;
  meta?: ReactNode;
  actions?: ReactNode;
  className?: string;
};

export default function PageHeader({
  icon: Icon,
  title,
  description,
  meta,
  actions,
  className,
}: PageHeaderProps) {
  return (
    <header className={cn("mb-6 sm:mb-7", MOTION_SECTION_ENTER_CLASS, className)}>
      {/* Reading order; on a phone the counts wrap under the title. */}
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
        <h1 className="order-1 flex min-w-0 flex-1 items-center gap-3 text-3xl font-semibold tracking-tight text-foreground sm:flex-none md:text-4xl">
          <Icon className="size-6 shrink-0 text-primary" aria-hidden="true" />
          <span>{title}</span>
        </h1>
        {meta ? (
          <div className="order-3 min-w-0 basis-full sm:order-2 sm:basis-auto">
            {meta}
          </div>
        ) : null}
        {actions ? (
          <div className="order-2 ml-auto shrink-0 sm:order-3">{actions}</div>
        ) : null}
      </div>
      {description ? (
        <p className="mt-1.5 max-w-2xl text-sm text-muted-foreground md:text-base">
          {description}
        </p>
      ) : null}
    </header>
  );
}
