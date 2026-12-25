import { useRef, type RefObject } from "react";
import BusyButton from "@/components/shared/BusyButton";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { formatTimecode } from "@/lib/format";
import { restoreFocusOnClose } from "@/hooks/useDialogFocusRestore";

type Props = {
  open: boolean;
  resumeTargetSec: number | null;
  /** Mid-media opens offer playing from there instead of starting over. */
  playFromSec?: number | null;
  pending: boolean;
  onResume: () => void;
  onStartFromBeginning: () => void;
  onPlayFrom?: () => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

export default function ResumeDialog({
  open,
  resumeTargetSec,
  playFromSec = null,
  pending,
  onResume,
  onStartFromBeginning,
  onPlayFrom,
  restoreFocusRef,
}: Props) {
  const resumeButtonRef = useRef<HTMLButtonElement | null>(null);
  const playFrom =
    playFromSec !== null && playFromSec > 0 && onPlayFrom
      ? { label: formatTimecode(playFromSec), select: onPlayFrom }
      : null;

  let description = "Resume your saved progress or start from the beginning.";
  if (resumeTargetSec !== null && playFrom) {
    description = `Resume from ${formatTimecode(resumeTargetSec)} or play from ${playFrom.label}.`;
  } else if (resumeTargetSec !== null) {
    description = `Resume from ${formatTimecode(resumeTargetSec)} or start from the beginning.`;
  }

  return (
    <Dialog open={open}>
      <DialogContent
        showCloseButton={false}
        size="lg"
        elevation="floating"
        onOpenAutoFocus={event => {
          event.preventDefault();
          resumeButtonRef.current?.focus({ preventScroll: true });
        }}
        onCloseAutoFocus={restoreFocusOnClose(restoreFocusRef)}
        onEscapeKeyDown={event => event.preventDefault()}
        onPointerDownOutside={event => event.preventDefault()}
        onInteractOutside={event => event.preventDefault()}
      >
        <DialogHeader>
          <DialogTitle>Resume playback?</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <BusyButton
            variant="outline"
            onClick={() => {
              if (playFrom) {
                playFrom.select();
                return;
              }
              onStartFromBeginning();
            }}
            busy={pending && !playFrom}
            busyLabel="Clearing progress..."
            disabled={pending}
          >
            {playFrom ? `Play from ${playFrom.label}` : "Start from beginning"}
          </BusyButton>
          <Button
            ref={resumeButtonRef}
            variant="accent"
            onClick={() => {
              onResume();
            }}
            disabled={pending}
          >
            Resume
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
