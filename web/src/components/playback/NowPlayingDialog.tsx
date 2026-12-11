import { ChevronDown, CircleAlert, Disc3, X } from "lucide-react";
import { useLayoutEffect, useRef } from "react";
import {
  Dialog,
  DialogDescription,
  DialogFullscreenContent,
  DialogTitle,
} from "@/components/ui/dialog";
import PlayerLikeButton from "@/components/playback/PlayerLikeButton";
import PlayerTransportControls from "@/components/playback/PlayerTransportControls";
import type { PlayerTransportProps } from "@/components/playback/PlayerTransportControls";
import ProgressBar from "@/components/playback/ProgressBar";
import VolumeControl from "@/components/playback/VolumeControl";
import { useShortcutHints } from "@/hooks/useShortcutHints";
import {
  MOTION_MEDIA_OVERLAY_ENTER_CLASS,
  PLAYER_ICON_BUTTON_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";
import type { QueueTrack } from "@/types/audio-player";

type NowPlayingDialogProps = {
  track: QueueTrack;
  artist: string;
  albumTitle: string;
  albumCover: string | null;
  isExpanded: boolean;
  onMinimize: () => void;
  onClose?: () => void;

  currentTime: number;
  duration: number;
  onSeek: (newTime: number) => void;
  audioRef: React.RefObject<HTMLAudioElement | null>;

  trackPosition: number;
  trackTotal: number;
  playbackError: string | null;

  transport: Omit<PlayerTransportProps, "variant">;
};

// data-audio-player: the global shortcuts treat it as the player's chrome.
export default function NowPlayingDialog({
  track,
  artist,
  albumTitle,
  albumCover,
  isExpanded,
  onMinimize,
  onClose,
  currentTime,
  duration,
  onSeek,
  audioRef,
  trackPosition,
  trackTotal,
  playbackError,
  transport,
}: NowPlayingDialogProps) {
  const { showShortcutHints, withShortcut } = useShortcutHints();
  const bodyRef = useRef<HTMLElement>(null);

  // On a short screen the body scrolls. Radix's focus trap wraps Tab with
  // preventScroll, and the entrance's zoom and a late error line move the
  // focused control after focus scrolled to it.
  const revealFocus = () => {
    const focused = document.activeElement;
    if (focused instanceof HTMLElement && bodyRef.current?.contains(focused)) {
      focused.scrollIntoView({ block: "nearest" });
    }
  };

  useLayoutEffect(() => {
    if (isExpanded && playbackError) revealFocus();
  }, [isExpanded, playbackError]);

  return (
    <Dialog
      open={isExpanded}
      onOpenChange={open => {
        if (!open) {
          onMinimize();
        }
      }}
    >
      {isExpanded && (
        <DialogFullscreenContent
          data-audio-player=""
          className={cn(
            MOTION_MEDIA_OVERLAY_ENTER_CLASS,
            "flex flex-col bg-linear-to-b from-background via-muted to-background",
          )}
          onOpenAutoFocus={event => {
            event.preventDefault();
            // Scrolls the body only when a short screen hides the button.
            transport.playPauseButtonRef?.current?.focus();
          }}
          onAnimationEnd={event => {
            if (event.target === event.currentTarget) revealFocus();
          }}
          onCloseAutoFocus={event => {
            event.preventDefault();
          }}
        >
          <DialogTitle className="sr-only">
            Now playing: {track.title} by {artist}
          </DialogTitle>
          {showShortcutHints && (
            <DialogDescription className="sr-only">
              Press Escape to minimize.
            </DialogDescription>
          )}

          <header className="flex items-center justify-between px-6 py-4">
            <button
              type="button"
              onClick={onMinimize}
              className={cn(
                PLAYER_ICON_BUTTON_CLASS,
                "size-10 hover:bg-accent/50",
              )}
              aria-label={withShortcut("Minimize player", "Escape")}
            >
              <ChevronDown className="size-5" aria-hidden="true" />
            </button>
            <div className="text-center" id="player-header">
              <p className="text-xs tracking-widest text-muted-foreground uppercase">
                Now Playing
              </p>
              <p className="mt-0.5 text-sm text-muted-foreground">{albumTitle}</p>
            </div>
            {onClose ? (
              <button
                type="button"
                onClick={onClose}
                className={cn(
                  PLAYER_ICON_BUTTON_CLASS,
                  "size-10 hover:bg-accent/50",
                )}
                aria-label="Stop playback and close player"
              >
                <X className="size-5" aria-hidden="true" />
              </button>
            ) : (
              <div className="size-10" aria-hidden="true" />
            )}
          </header>

          {/* Scrolls on short screens so the transport stays reachable. Auto
              margins centre what fits and, unlike justify-center, never push
              the top out of reach (`safe center` needs Safari 17.6). */}
          <main
            ref={bodyRef}
            // Keyboard focus only: a pointer press would scroll its target
            // out from under the pointer mid-click.
            onFocus={event => {
              if (event.target.matches(":focus-visible")) revealFocus();
            }}
            className="flex min-h-0 flex-1 flex-col items-center overflow-y-auto overscroll-contain px-8 pb-8">
            <div
              className="mt-auto mb-8 size-72 shrink-0 overflow-hidden rounded-2xl shadow-floating sm:size-80 md:size-96"
            >
              {albumCover ? (
                <img
                  src={albumCover}
                  alt={`Album cover for ${albumTitle}`}
                  className="size-full object-cover"
                />
              ) : (
                <div
                  className="flex size-full items-center justify-center bg-muted"
                  role="img"
                  aria-label="No album cover available"
                >
                  <Disc3 className="size-24 text-muted-foreground" aria-hidden="true" />
                </div>
              )}
            </div>

            {/* A mirrored spacer keeps the title centred beside its heart. */}
            <div className="mb-8 w-full max-w-md text-center">
              <div className="flex items-center justify-center gap-3">
                <div className="size-10 shrink-0" aria-hidden="true" />
                <h1
                  id="track-title"
                  className="min-w-0 truncate text-2xl font-bold text-foreground sm:text-3xl"
                >
                  {track.title}
                </h1>
                <PlayerLikeButton
                  trackId={track.id}
                  trackTitle={track.title}
                  variant="expanded"
                />
              </div>
              <p className="mt-1 truncate text-lg text-primary">{artist}</p>
              {/* The player's live region announces it, open or not. */}
              {playbackError && (
                <p
                  className="mt-2 flex items-center justify-center gap-1.5 text-sm text-destructive"
                >
                  <CircleAlert className="size-4 shrink-0" aria-hidden="true" />
                  {playbackError}
                </p>
              )}
            </div>

            <ProgressBar
              currentTime={currentTime}
              duration={duration}
              onSeek={onSeek}
              variant="expanded"
              resetKey={track.id}
            />

            <PlayerTransportControls variant="expanded" {...transport} />

            <div className="mt-6">
              <VolumeControl mediaRef={audioRef} variant="expanded" />
            </div>

            <p className="mt-4 mb-auto text-sm text-muted-foreground">
              Track {trackPosition} of {trackTotal}
            </p>
          </main>
        </DialogFullscreenContent>
      )}
    </Dialog>
  );
}
