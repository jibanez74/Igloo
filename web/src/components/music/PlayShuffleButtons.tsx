import { Play, Shuffle } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";

type PlayShuffleButtonsProps = {
  playLabel: string;
  playAriaLabel?: string;
  shuffleAriaLabel: string;
  onPlay: () => void;
  onShuffle: () => void;
  isLoading?: boolean;
};

/**
 * Never disabled: a disabled media control is unreachable under iOS
 * VoiceOver. `size="lg"` re-declares rounded-md, so Shuffle re-asserts
 * rounded-full (§1.6).
 */
export default function PlayShuffleButtons({
  playLabel,
  playAriaLabel,
  shuffleAriaLabel,
  onPlay,
  onShuffle,
  isLoading = false,
}: PlayShuffleButtonsProps) {
  return (
    <>
      <Button
        type="button"
        variant="accent"
        shape="pill"
        size="lg"
        onClick={onPlay}
        className="w-full font-semibold shadow-glow sm:w-auto"
        aria-label={playAriaLabel}
      >
        {isLoading ? (
          <Spinner />
        ) : (
          <Play className="size-4 fill-current" aria-hidden="true" />
        )}
        {playLabel}
      </Button>
      <Button
        type="button"
        variant="outline"
        shape="pill"
        size="lg"
        onClick={onShuffle}
        className="w-full font-semibold sm:w-auto"
        aria-label={shuffleAriaLabel}
      >
        {isLoading ? (
          <Spinner />
        ) : (
          <Shuffle className="size-4" aria-hidden="true" />
        )}
        Shuffle
      </Button>
    </>
  );
}
