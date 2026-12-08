import { useQueryClient } from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import {
  refreshAlbum,
  refreshMusician,
  resetAlbumMatch,
  resetMusicianMatch,
} from "@/lib/api";
import { invalidateLibraryQueries } from "@/lib/library-cache";
import { showActionFailed, showSuccess } from "@/lib/toast-helpers";

type MusicMatchEntity = {
  kind: "album" | "musician";
  id: number;
  label: string;
};

export function useMusicMatchActions({ kind, id, label }: MusicMatchEntity) {
  const queryClient = useQueryClient();
  const noun = kind === "album" ? "album" : "artist";

  const refresh = useSessionMutation({
    mutationFn: () => (kind === "album" ? refreshAlbum(id) : refreshMusician(id)),
    onSuccess: result => {
      if (result.error) {
        showActionFailed(`refresh ${noun} metadata`, result);
        return;
      }
      showSuccess(
        "Refresh started",
        `"${label}" is looked up again ahead of the rest of the library.`,
      );
    },
    onError: () => showActionFailed(`refresh ${noun} metadata`),
  });

  const reset = useSessionMutation({
    mutationFn: () =>
      kind === "album" ? resetAlbumMatch(id) : resetMusicianMatch(id),
    onSuccess: result => {
      if (result.error) {
        showActionFailed(`reset ${noun} match`, result);
        return;
      }
      invalidateLibraryQueries(queryClient, "music");
      showSuccess(
        "Match reset",
        `"${label}" is matched automatically again.`,
      );
    },
    onError: () => showActionFailed(`reset ${noun} match`),
  });

  return { refresh, reset };
}
