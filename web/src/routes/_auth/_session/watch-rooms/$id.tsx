import type { ReactNode } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { useSuspendMusicPlayback } from "@/hooks/useSuspendMusicPlayback";
import { SHELL_CONTENT_PADDING_CLASS } from "@/lib/constants";
import { preloadHlsLight } from "@/lib/hls-loader";
import { watchRoomQueryOpts } from "@/lib/query-opts";
import { parseRouteId } from "@/lib/route-id";
import { fallbackHead, missingHeadData, routeHead } from "@/lib/route-head";
import { cn } from "@/lib/utils";
import { WatchRoomPage } from "@/components/watch-room/WatchRoomPage";
import { WatchRoomLoading, WatchRoomUnavailable } from "@/components/watch-room/WatchRoomStatus";
import { loadStatic } from "@/lib/route-loads";

export const Route = createFileRoute("/_auth/_session/watch-rooms/$id")({
  // A page of cards, not one player surface: RoomFrame restores the padding.
  staticData: { immersive: true },
  params: {
    parse: params => ({ id: parseRouteId(params.id) }),
    stringify: params => ({ id: String(params.id) }),
  },
  loader: async ({ context, params: { id } }) => {
    if (id === null) return { movieTitle: null };

    const res = await loadStatic(context.queryClient, watchRoomQueryOpts(id));
    if (res.error) return { movieTitle: missingHeadData(res) };
    const playbackMode = res.data.room?.playback_mode;
    if (playbackMode && playbackMode !== "direct") preloadHlsLight();
    return { movieTitle: res.data.room?.movie_title || undefined };
  },
  head: ({ loaderData }) => {
    const movieTitle = loaderData?.movieTitle;
    return movieTitle
      ? routeHead(
          `${movieTitle} Watch Room`,
          `Watch ${movieTitle} together in a shared synchronized room.`,
        )
      : fallbackHead("Watch Room", movieTitle);
  },
  pendingComponent: WatchRoomPending,
  component: WatchRoomRoute,
});

// A Shuffle all can land while the room loads, before the page suspends music.
function WatchRoomPending() {
  useSuspendMusicPlayback();
  return <RoomFrame><WatchRoomLoading /></RoomFrame>;
}

function RoomFrame({ children }: { children: ReactNode }) {
  return <div className={cn("flex min-w-0 flex-1 flex-col", SHELL_CONTENT_PADDING_CLASS)}>{children}</div>;
}

function WatchRoomRoute() {
  const { id } = Route.useParams();
  const navigate = Route.useNavigate();

  if (id === null) {
    return (
      <RoomFrame>
        <WatchRoomUnavailable
          message="This watch room link is invalid."
          onBackHome={() => navigate({ to: "/" })}
        />
      </RoomFrame>
    );
  }
  return (
    <RoomFrame>
      {/* Keyed: its connection, recovery budget and player state belong to
         one room, and the router reuses the component across ids. */}
      <WatchRoomPage key={id} roomId={id} />
    </RoomFrame>
  );
}
