import { useEffect, useState, useRef } from "react";
import { LIVE_ANNOUNCE_DELAY_MS } from "@/lib/constants";
import { clearTimeoutRef } from "@/lib/utils";

type LiveAnnouncerProps = {
  message: string | undefined;
  announcementKey?: string | number;
  politeness?: "polite" | "assertive";
};

export default function LiveAnnouncer({
  message,
  announcementKey,
  politeness = "polite",
}: LiveAnnouncerProps) {
  // Two alternating slots, so a repeated message is still announced.
  const [announcement, setAnnouncement] = useState({ text: "", slot: 0 });
  const timeoutRef = useRef<number | null>(null);

  useEffect(() => {
    clearTimeoutRef(timeoutRef);

    if (!message) {
      return;
    }

    // So the live region is in the DOM first.
    timeoutRef.current = window.setTimeout(() => {
      setAnnouncement((prev) => ({
        text: message,
        slot: prev.slot === 0 ? 1 : 0,
      }));
    }, LIVE_ANNOUNCE_DELAY_MS);

    return () => clearTimeoutRef(timeoutRef);
  }, [message, announcementKey]);

  return (
    <div className="sr-only" aria-atomic="true">
      <div
        role="status"
        aria-live={politeness}
        aria-relevant="additions text"
      >
        {announcement.slot === 0 ? announcement.text : ""}
      </div>
      <div
        role="status"
        aria-live={politeness}
        aria-relevant="additions text"
      >
        {announcement.slot === 1 ? announcement.text : ""}
      </div>
    </div>
  );
}
