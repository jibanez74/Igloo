import { useEffect, useRef, useState, type RefObject } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import PlaybackSettingsDialog from "@/components/movies/PlaybackSettingsDialog";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { getMovieTechnicalDetails } from "@/lib/api";
import { movieTechnicalDetailsQueryOpts } from "@/lib/query-opts";
import { showActionFailed, showInfo } from "@/lib/toast-helpers";
import { watchRoomCapabilities } from "@/lib/watch-room";
import type { ApiResponseType } from "@/types/api";
import type { MovieTechnicalDetailsResponse } from "@/types/movies";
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

const trackList = ({ audio_streams, subtitles }: MovieTechnicalDetailsResponse) =>
  JSON.stringify([audio_streams, subtitles]);

/** The page announces the change, to its owner as to everybody. */
export default function WatchRoomSettingsDialog({
  room,
  open,
  onOpenChange,
  onSave,
  restoreFocusRef,
}: WatchRoomSettingsDialogProps) {
  const queryClient = useQueryClient();
  const techOpts = movieTechnicalDetailsQueryOpts(room.movie_id);
  const { data: techData } = useQuery(techOpts);
  // The tracks that the owner was shown first, or told of since.
  const [knownTracks, setKnownTracks] = useState<string | null>(null);
  const shownTracks = techData?.data ? trackList(techData.data) : null;
  if (knownTracks === null && shownTracks !== null) setKnownTracks(shownTracks);
  // What a later page of the room reads is newer than this dialog's own read.
  const closedRef = useRef(false);
  useEffect(() => {
    closedRef.current = false;
    return () => {
      closedRef.current = true;
    };
  }, []);

  const mutation = useSessionMutation({
    networkMode: "always",
    mutationFn: async ({ settings, shown }: { settings: PlaybackSettings; shown: MovieTechnicalDetailsResponse | undefined }) => {
      const { mode, audioTrack, subtitleTrack } = settings;
      // A choice is a track's place in the file. In another file that is another
      // track, for everyone in the room. The server checks the ids against the file
      // it has; here, whether the owner chose among these tracks: a read that began
      // before can have brought the old ones back.
      if (shown && trackList(shown) === knownTracks) {
        const answer = await onSave({
          mode,
          audio_track: audioTrack,
          subtitle_track: subtitleTrack,
          audio_stream_id: shown.audio_streams[audioTrack]?.id,
          subtitle_id: subtitleTrack === null ? undefined : shown.subtitles[subtitleTrack]?.id,
        });
        if (!answer.error || answer.status !== 409) return { answer };
      }
      const { queryKey } = techOpts;
      void queryClient.invalidateQueries({ queryKey, refetchType: "none" });
      const stored = () => queryClient.getQueryState(queryKey)?.dataUpdateCount;
      let tech, before;
      do {
        // Again when others were stored meanwhile: those can be newer than this answer.
        before = stored();
        tech = await getMovieTechnicalDetails(room.movie_id);
        if (tech.error) return { answer: tech };
      } while (stored() !== before);
      // A read that began before would bring the old tracks back.
      if (!closedRef.current) await queryClient.cancelQueries({ queryKey });
      return { otherFile: tech };
    },
    onSuccess: ({ answer, otherFile }) => {
      if (otherFile) {
        if (!closedRef.current) queryClient.setQueryData(techOpts.queryKey, otherFile);
        setKnownTracks(trackList(otherFile.data));
        showInfo(
          "This movie's file has changed",
          "Nothing was saved. Check the quality, the audio track and the subtitles, then save again.",
        );
        return;
      }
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
      onSave={settings => mutation.mutate({ settings, shown: techData?.data ?? undefined })}
      restoreFocusRef={restoreFocusRef}
    />
  );
}
