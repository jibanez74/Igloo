import * as React from "react"
import { Tabs as TabsPrimitive } from "radix-ui"

import { FOCUS_VISIBLE_RING_CLASS } from "@/lib/constants"
import { cn } from "@/lib/utils"

function Tabs({ className, ...props }: React.ComponentProps<typeof TabsPrimitive.Root>) {
  return (
    <TabsPrimitive.Root
      data-slot="tabs"
      className={cn("flex flex-col gap-2", className)}
      {...props}
    />
  )
}

function TabsList({ className, ...props }: React.ComponentProps<typeof TabsPrimitive.List>) {
  return (
    <TabsPrimitive.List
      data-slot="tabs-list"
      className={cn(
        "inline-flex h-9 w-fit items-center justify-center gap-1 rounded-lg border border-border/50 bg-muted/50 p-1 text-muted-foreground",
        className
      )}
      {...props}
    />
  )
}

function TabsTrigger({ className, ...props }: React.ComponentProps<typeof TabsPrimitive.Trigger>) {
  return (
    <TabsPrimitive.Trigger
      data-slot="tabs-trigger"
      className={cn(
        "inline-flex h-[calc(100%-1px)] flex-1 items-center justify-center gap-1.5 rounded-md border border-transparent px-2 py-1 text-sm font-medium whitespace-nowrap text-muted-foreground transition-[color,box-shadow] duration-micro hover:text-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-1 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50 data-[state=active]:border-primary data-[state=active]:bg-primary data-[state=active]:text-primary-foreground data-[state=active]:shadow-glow motion-reduce:transition-none [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
        // Forced colors take the fill that shows the selected tab, so there it
        // gets a frame (§1.7), in ::after: a border would move the tabs beside
        // it, and the outline is the focus, kept 1px clear of the frame.
        // eslint-disable-next-line shadcn/no-arbitrary-values -- a system color, which forced colors keep; the theme has none.
        "forced-colors:relative forced-colors:focus-visible:outline-2 forced-colors:focus-visible:outline-offset-1 forced-colors:data-[state=active]:after:absolute forced-colors:data-[state=active]:after:-inset-px forced-colors:data-[state=active]:after:rounded-md forced-colors:data-[state=active]:after:border-3 forced-colors:data-[state=active]:after:border-[Highlight]",
        className
      )}
      {...props}
    />
  )
}

function TabsContent({ className, ...props }: React.ComponentProps<typeof TabsPrimitive.Content>) {
  return (
    <TabsPrimitive.Content
      data-slot="tabs-content"
      // Radix makes the panel a tab stop, so it takes the shared ring (§1.7).
      className={cn("flex-1 rounded-sm", FOCUS_VISIBLE_RING_CLASS, className)}
      {...props}
    />
  )
}

export { Tabs, TabsList, TabsTrigger, TabsContent }
