import type { RefObject } from "react";
import PlaybackSettingsDialog from "@/components/movies/PlaybackSettingsDialog";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { showActionFailed } from "@/lib/toast-helpers";
import { watchRoomCapabilities } from "@/lib/watch-room";
import type { ApiResponseType } from "@/types/api";
import type { PlaybackSettings } from "@/types/playback";
import type {
  UpdateWatchRoomSettingsRequestType,
  WatchRoomDetailType,
  WatchRoomResponseType,
} from "@/types/watch-rooms";

type WatchRoomSettingsDialogProps = {
  room: WatchRoomDetailType;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSave: (settings: UpdateWatchRoomSettingsRequestType) => Promise<ApiResponseType<WatchRoomResponseType>>;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

/** The page announces the change, to its owner as to everybody. */
export default function WatchRoomSettingsDialog({
  room,
  open,
  onOpenChange,
  onSave,
  restoreFocusRef,
}: WatchRoomSettingsDialogProps) {
  const mutation = useSessionMutation({
    networkMode: "always",
    mutationFn: ({ mode, audioTrack, subtitleTrack }: PlaybackSettings) =>
      onSave({ mode, audio_track: audioTrack, subtitle_track: subtitleTrack }),
    onSuccess: answer => {
      if (answer.error) {
        showActionFailed("change the playback settings", answer);
        return;
      }
      onOpenChange(false);
    },
    onError: () => {
      showActionFailed("change the playback settings");
    },
  });
  return (
    <PlaybackSettingsDialog
      movieId={room.movie_id}
      open={open}
      onOpenChange={onOpenChange}
      settings={{
        mode: room.playback_mode,
        audioTrack: room.audio_track,
        subtitleTrack: room.subtitle_track,
      }}
      description="Choose the quality, soundtrack and subtitles for everyone in this room."
      capabilities={watchRoomCapabilities()}
      // Other members may play them, and a save changes only what the owner chose.
      keepsSettings
      saveLabel="Save for everyone"
      busy={mutation.isPending}
      onSave={settings => mutation.mutate(settings)}
      restoreFocusRef={restoreFocusRef}
    />
  );
}
