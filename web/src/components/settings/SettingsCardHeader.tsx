import type { ReactNode, Ref } from "react";
import type { LucideIcon } from "lucide-react";
import {
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { cn } from "@/lib/utils";

type SettingsCardHeaderProps = {
  icon: LucideIcon;
  title: string;
  description?: string;
  titleId?: string;
  titleRef?: Ref<HTMLHeadingElement>;
  tone?: "default" | "destructive";
  action?: ReactNode;
};

/**
 * An `<h2>` through `CardTitle asChild`, so pages stay navigable by heading.
 */
export default function SettingsCardHeader({
  icon: Icon,
  title,
  description,
  titleId,
  titleRef,
  tone = "default",
  action,
}: SettingsCardHeaderProps) {
  const destructive = tone === "destructive";

  const heading = (
    <>
      <CardTitle
        asChild
        id={titleId}
        tone={tone}
        className="flex items-center gap-2"
      >
        {/* Un-ringed, as any heading focused from script is (§1.7). */}
        <h2
          ref={titleRef}
          tabIndex={titleRef ? -1 : undefined}
          className={titleRef ? "outline-hidden" : undefined}
        >
          <Icon
            className={cn("size-5", !destructive && "text-primary")}
            aria-hidden="true"
          />
          {title}
        </h2>
      </CardTitle>
      {description && (
        <CardDescription className={cn(destructive && "text-destructive")}>
          {description}
        </CardDescription>
      )}
    </>
  );

  if (!action) {
    return <CardHeader>{heading}</CardHeader>;
  }

  return (
    <CardHeader className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
      <div className="grid gap-2">{heading}</div>
      {action}
    </CardHeader>
  );
}
