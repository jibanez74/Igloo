import * as React from "react"
import { XIcon } from "lucide-react"
import { Dialog as DialogPrimitive } from "radix-ui"

import { FOCUS_VISIBLE_RING_CLASS, FORCED_COLORS_EDGE_CLASS } from "@/lib/constants"
import { cn } from "@/lib/utils"

const DialogBusyContext = React.createContext(false)

/**
 * `busy`, with a controlled `open`, while the dialog's request runs: nothing the
 * reader does closes it, so its answer finds the dialog that sent it. Its mutation needs `networkMode: "always"`: one that
 * waits for the connection would hold the reader until it is back.
 */
function Dialog({
  busy = false,
  onOpenChange,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Root> & { busy?: boolean }) {
  const handleOpenChange = (open: boolean) => {
    if (busy && !open) return
    onOpenChange?.(open)
  }
  return (
    <DialogBusyContext value={busy}>
      <DialogPrimitive.Root onOpenChange={handleOpenChange} {...props} />
    </DialogBusyContext>
  )
}

const DialogPortal = DialogPrimitive.Portal

function DialogOverlay({
  className,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Overlay>) {
  return (
    <DialogPrimitive.Overlay
      data-slot="dialog-overlay"
      className={cn(
        "fixed inset-0 z-modal bg-black/50 duration-standard data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:animate-in data-[state=open]:fade-in-0 motion-reduce:animate-none",
        className
      )}
      {...props}
    />
  )
}

const DIALOG_SIZES = {
  md: "sm:max-w-md",
  lg: "sm:max-w-lg",
  xl: "sm:max-w-xl",
  "2xl": "sm:max-w-2xl",
} as const

const DIALOG_ELEVATIONS = { raised: "shadow-lg", floating: "shadow-floating" } as const

function DialogContent({
  className,
  children,
  size = "md",
  elevation = "raised",
  showCloseButton = true,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Content> & {
  size?: keyof typeof DIALOG_SIZES
  elevation?: keyof typeof DIALOG_ELEVATIONS
  showCloseButton?: boolean
}) {
  const busy = React.use(DialogBusyContext)
  return (
    <DialogPortal data-slot="dialog-portal">
      <DialogOverlay />
      <DialogPrimitive.Content
        data-slot="dialog-content"
        className={cn(
          "fixed top-[50%] left-[50%] z-modal grid w-full max-w-[calc(100%-2rem)] translate-[-50%] gap-4 rounded-lg border bg-card p-6 duration-standard focus:outline-hidden data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-95 data-[state=open]:animate-in data-[state=open]:fade-in-0 data-[state=open]:zoom-in-95 motion-reduce:animate-none",
          DIALOG_SIZES[size],
          DIALOG_ELEVATIONS[elevation],
          className
        )}
        {...props}
      >
        {children}
        {showCloseButton && (
          <DialogPrimitive.Close
            data-slot="dialog-close"
            disabled={busy}
            className={cn(
              "absolute top-4 right-4 rounded-xs opacity-70 transition-opacity duration-micro hover:opacity-100 disabled:pointer-events-none disabled:opacity-30 data-[state=open]:bg-accent data-[state=open]:text-muted-foreground motion-reduce:transition-none [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
              FORCED_COLORS_EDGE_CLASS,
              FOCUS_VISIBLE_RING_CLASS
            )}
          >
            <XIcon />
            <span className="sr-only">Close</span>
          </DialogPrimitive.Close>
        )}
      </DialogPrimitive.Content>
    </DialogPortal>
  )
}

function DialogFullscreenContent({
  className,
  children,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Content>) {
  return (
    <DialogPortal data-slot="dialog-portal">
      <DialogPrimitive.Content
        data-slot="dialog-fullscreen-content"
        className={cn("fixed inset-0 z-modal focus:outline-hidden", className)}
        {...props}
      >
        {children}
      </DialogPrimitive.Content>
    </DialogPortal>
  )
}

function DialogHeader({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="dialog-header"
      className={cn("flex flex-col gap-2 text-center sm:text-left", className)}
      {...props}
    />
  )
}

function DialogFooter({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="dialog-footer"
      className={cn("flex flex-col-reverse gap-2 sm:flex-row sm:justify-end", className)}
      {...props}
    />
  )
}

function DialogTitle({
  className,
  tone = "default",
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Title> & { tone?: "default" | "destructive" }) {
  return (
    <DialogPrimitive.Title
      data-slot="dialog-title"
      className={cn(
        "text-lg leading-none font-semibold",
        tone === "destructive" && "text-destructive",
        className
      )}
      {...props}
    />
  )
}

function DialogDescription({
  className,
  ...props
}: React.ComponentProps<typeof DialogPrimitive.Description>) {
  return (
    <DialogPrimitive.Description
      data-slot="dialog-description"
      className={cn("text-sm text-muted-foreground", className)}
      {...props}
    />
  )
}

export {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogFullscreenContent,
  DialogHeader,
  DialogTitle,
}
