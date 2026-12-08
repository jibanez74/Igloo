import * as React from "react";

import { cn } from "@/lib/utils";

type LabelProps = React.ComponentProps<"label"> & {
  tone?: "default" | "muted";
};

function Label({ className, tone = "default", ...props }: LabelProps) {
  return (
    <label
      data-slot="label"
      className={cn(
        "mb-1 block text-sm font-medium",
        tone === "muted" ? "text-muted-foreground" : "text-foreground",
        "peer-disabled:cursor-not-allowed peer-disabled:opacity-70",
        className
      )}
      {...props}
    />
  );
}

export { Label };

