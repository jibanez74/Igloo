import { useEffect, useRef } from "react";
import { AlertCircle, ArrowLeft, RotateCcw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";

// Apart from WatchRoomPage: the route's pending view loads with the entry
// chunk, and importing the page would bring the whole player in.

export function WatchRoomLoading() {
  return (
    <div className="flex min-h-[60vh] items-center justify-center px-4">
      <div className="text-center">
        <Spinner size="2xl" tone="primary" className="mx-auto mb-4" />
        <p className="text-lg font-medium text-foreground">Loading watch room...</p>
      </div>
    </div>
  );
}

type WatchRoomUnavailableProps = { message: string; onBackHome: () => void };

export function WatchRoomUnavailable({ message, onBackHome }: WatchRoomUnavailableProps) {
  return (
    <div className="flex min-h-[60vh] items-center justify-center px-4">
      {/* Replaces the room or its loading screen, so it announces itself. */}
      <div role="alert" className="max-w-md text-center">
        <div className="mx-auto mb-6 flex size-20 items-center justify-center rounded-full bg-destructive/10">
          <AlertCircle className="size-10 text-destructive" aria-hidden="true" />
        </div>
        <h1 className="mb-2 text-xl font-semibold text-foreground">Watch room unavailable</h1>
        <p className="mb-6 text-muted-foreground">{message}</p>
        <Button size="xl" shape="pill" onClick={onBackHome} className="font-semibold shadow-glow">
          <ArrowLeft className="size-5" aria-hidden="true" />
          Back home
        </Button>
      </div>
    </div>
  );
}

type WatchRoomFileChangedProps = { message: string; onReopen: () => void };

/** In the player's place, inside the room's page. */
export function WatchRoomFileChanged({ message, onReopen }: WatchRoomFileChangedProps) {
  const buttonRef = useRef<HTMLButtonElement>(null);
  // The player took the focused control with it.
  useEffect(() => {
    if (document.activeElement === document.body) buttonRef.current?.focus();
  }, []);

  return (
    <section
      role="alert"
      className="flex min-h-[50vh] flex-col items-center justify-center rounded-2xl border border-border bg-card/90 p-6 text-center"
    >
      <AlertCircle className="mb-4 size-10 text-destructive" aria-hidden="true" />
      <h2 className="mb-2 text-xl font-semibold text-foreground">This movie's file has changed</h2>
      <p className="mb-6 max-w-md text-muted-foreground">{message}</p>
      <Button ref={buttonRef} size="xl" shape="pill" onClick={onReopen}>
        <RotateCcw className="size-5" aria-hidden="true" />
        Open room again
      </Button>
    </section>
  );
}
