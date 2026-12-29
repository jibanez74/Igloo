import { useState, type RefObject } from "react";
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
import type { WatchRoomDetailType, WatchRoomResponseType } from "@/types/watch-rooms";

type WatchRoomSettingsDialogProps = {
  room: WatchRoomDetailType;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSave: (settings: PlaybackSettings) => Promise<ApiResponseType<WatchRoomResponseType>>;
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

  const mutation = useSessionMutation({
    networkMode: "always",
    // The server is sent a track's place in the file. In another file that is
    // another track, for everyone in the room.
    mutationFn: async ({ settings, tracksAtPress }: { settings: PlaybackSettings; tracksAtPress: string | null }) => {
      const tech = await getMovieTechnicalDetails(room.movie_id);
      if (tech.error) return { answer: tech };
      // Also those on screen: a read that began before can have brought the old ones back.
      const tracks = trackList(tech.data);
      if (tracks === knownTracks && tracks === tracksAtPress) return { answer: await onSave(settings) };
      // A read that began before would bring the old tracks back.
      await queryClient.cancelQueries({ queryKey: techOpts.queryKey });
      return { otherFile: tech };
    },
    onSuccess: ({ answer, otherFile }) => {
      if (otherFile) {
        queryClient.setQueryData(techOpts.queryKey, otherFile);
        setKnownTracks(trackList(otherFile.data));
        showInfo(
          "This movie's file has changed",
          "Nothing was saved. Check the audio track and the subtitles, then save again.",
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
      onSave={settings => mutation.mutate({ settings, tracksAtPress: shownTracks })}
      restoreFocusRef={restoreFocusRef}
    />
  );
}
