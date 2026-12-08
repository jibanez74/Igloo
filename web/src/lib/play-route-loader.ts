import type { QueryClient } from "@tanstack/react-query";
import { preloadHlsLight } from "@/lib/hls-loader";
import {
  getAvailableModes,
  getDefaultPlaybackSettings,
  getPrimaryVideoStream,
  playbackDefaultsInput,
} from "@/lib/playback";
import { getDevicePlaybackPreferences } from "@/lib/playback-preferences";
import {
  authUserQueryOpts,
  mediaTechnicalDetailsQueryOpts,
  playbackSettingsFromResponse,
  playbackSettingsQueryOpts,
  playbackTechnicalFile,
} from "@/lib/query-opts";
import {
  playbackSettingsToPlaySearch,
  type PlaySearchParams,
} from "@/lib/route-search";
import type { PlaybackMediaRef } from "@/types/playback";

type PlayRouteLoaderArgs = {
  queryClient: QueryClient;
  media: PlaybackMediaRef;
  ensureDetails: () => Promise<unknown>;
  deps: Partial<Pick<PlaySearchParams, "mode" | "start" | "autoplay">>;
};

/**
 * Resolves the canonical search to redirect to when the URL has no mode;
 * null means the page renders as is and reports the failure itself.
 */
export async function loadPlayRoute({
  queryClient,
  media,
  ensureDetails,
  deps,
}: PlayRouteLoaderArgs): Promise<PlaySearchParams | null> {
  if (deps.mode !== undefined) {
    if (deps.mode !== "direct") preloadHlsLight();
    // Warm without blocking navigation, or the player skeleton would wait for
    // every query; the component's own queries join these fetches.
    void (async () => {
      const authRes = await queryClient.query({
        ...authUserQueryOpts(),
        staleTime: "static",
      });
      if (authRes.error) return;
      await Promise.all([
        ensureDetails(),
        queryClient.query({
          ...mediaTechnicalDetailsQueryOpts(media),
          staleTime: "static",
        }),
        queryClient.query({
          ...playbackSettingsQueryOpts(),
          staleTime: "static",
        }),
      ]);
    })().catch(() => {});
    return null;
  }

  const authRes = await queryClient.query({
    ...authUserQueryOpts(),
    staleTime: "static",
  });
  if (authRes.error) return null;

  const [, techRes, playbackRes] = await Promise.all([
    ensureDetails(),
    queryClient.query({
      ...mediaTechnicalDetailsQueryOpts(media),
      staleTime: "static",
    }),
    queryClient.query({ ...playbackSettingsQueryOpts(), staleTime: "static" }),
  ]);

  const techData = !techRes.error ? techRes.data : null;
  if (!techData) return null;

  const videoStreams = techData.video_streams ?? [];
  const audioStreams = techData.audio_streams ?? [];
  const subtitleStreams = techData.subtitles ?? [];
  const primaryVideo = getPrimaryVideoStream(videoStreams);
  const serverSettings = playbackSettingsFromResponse(playbackRes);
  const availableModes = getAvailableModes({
    video: primaryVideo,
    videoStreamsLoaded: true,
    audioStreams,
    mimeType: playbackTechnicalFile(techData).mime_type,
    maxTranscodeHeight: serverSettings?.max_transcode_height,
  });
  if (availableModes.length === 0) return null;

  const resolved = getDefaultPlaybackSettings(
    availableModes,
    playbackDefaultsInput(
      getDevicePlaybackPreferences(authRes.data.user.id),
      serverSettings,
    ),
    audioStreams,
    subtitleStreams,
  );
  if (resolved.mode !== "direct") preloadHlsLight();

  return {
    ...playbackSettingsToPlaySearch(resolved),
    start: deps.start ?? 0,
    autoplay: deps.autoplay,
  };
}
