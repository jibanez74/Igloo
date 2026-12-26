import { useRef, type ComponentProps, type MouseEvent } from "react";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { cn } from "@/lib/utils";

type BusyButtonProps = Omit<ComponentProps<typeof Button>, "asChild"> & {
  busy: boolean;
  /** Shown and announced while busy, so it says what is happening: "Deleting...". */
  busyLabel: string;
};

/**
 * The button that sends a dialog's request. It keeps focus while the request
 * runs, which `disabled` would drop to the page body, and announces the wait.
 */
export default function BusyButton({
  busy,
  busyLabel,
  disabled,
  children,
  className,
  onClick,
  ...props
}: BusyButtonProps) {
  const pressedRef = useRef(false);

  // `busy` follows a press a moment later. On a slow device a second press can
  // come in between, and would send the request twice. Two timers: a form's
  // submit comes after the click, and its `busy` waits behind the first one.
  const handleClick = (event: MouseEvent<HTMLButtonElement>) => {
    if (pressedRef.current) {
      event.preventDefault();
      return;
    }
    pressedRef.current = true;
    onClick?.(event);
    window.setTimeout(() => {
      window.setTimeout(() => {
        pressedRef.current = false;
      }, 0);
    }, 0);
  };

  return (
    <>
      {/* First, so a stack's spacing never sees it as the last child. */}
      <span role="status" className="sr-only">{busy ? busyLabel : ""}</span>
      <Button
        busy={busy}
        disabled={disabled && !busy}
        // The spinner shows the wait; the label is there to be read.
        className={cn("opacity-100", className)}
        onClick={handleClick}
        {...props}
      >
        {busy ? <><Spinner aria-hidden="true" />{busyLabel}</> : children}
      </Button>
    </>
  );
}
