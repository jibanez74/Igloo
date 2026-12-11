import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

// The scroll margin keeps a focused control above a sticky Save bar (tallest
// below `lg`: the mini player is two rows tall below `md`, and the bar
// itself wraps beside the sidebar up to `lg`).
const PAGE_CLASS =
  "@container max-w-5xl space-y-6 [&_:is(button,input,select)]:scroll-mb-72 lg:[&_:is(button,input,select)]:scroll-mb-44";

type SettingsPageProps =
  | ({ as?: "div" } & ComponentProps<"div">)
  | ({ as: "form" } & ComponentProps<"form">);

export default function SettingsPage(props: SettingsPageProps) {
  if (props.as === "form") {
    const { as, className, ...rest } = props;
    return <form className={cn(PAGE_CLASS, className)} {...rest} />;
  }

  const { as, className, ...rest } = props;
  return <div className={cn(PAGE_CLASS, className)} {...rest} />;
}
