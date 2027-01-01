import { useRef, useState, type RefObject } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { showAdded, showActionFailed, showInfo } from "@/lib/toast-helpers";
import { Check, ListMusic, ListVideo, Plus, type LucideIcon } from "lucide-react";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";
import { playlistPickerQueryOpts } from "@/lib/query-opts";
import {
  invalidatePlaylistContents,
  PLAYLIST_KINDS,
  type CreatedPlaylist,
  type PlaylistKind,
  type PlaylistPickerRow,
} from "@/lib/playlist-kinds";
import { capitalize, pluralize } from "@/lib/format";
import {
  BUSY_CONTROL_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  MOTION_MICRO_COLORS_CLASS,
} from "@/lib/constants";
import BusyButton from "@/components/shared/BusyButton";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import PlaylistFormDialog from "@/components/shared/PlaylistFormDialog";
import { restoreFocusOnClose } from "@/hooks/useDialogFocusRestore";
import { useFocusHandoff } from "@/hooks/useFocusHandoff";
import type { ApiFailureType } from "@/types/api";

const PICKER_EMPTY_ICONS: Record<PlaylistKind, LucideIcon> = { music: ListMusic, movie: ListVideo };

const NO_PLAYLISTS_MESSAGE = "No playlists yet. Create one to get started.";
const NO_MATCH_MESSAGE = "No playlists match your search.";
const LOAD_FAILED_MESSAGE = "Couldn’t load your playlists.";

// "Try again" may hold focus when the alert goes, after a press or a refetch
// of its own: the picker's title takes it. Called before the alert is removed.
const handOffAlertFocus = (alert: HTMLDivElement) => () => {
  if (!alert.contains(document.activeElement)) return;
  alert
    .closest('[role="dialog"]')
    ?.querySelector<HTMLElement>('[data-slot="dialog-title"]')
    ?.focus();
};

type AddToPlaylistDialogProps = {
  kind: PlaylistKind;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  itemId: number;
  itemTitle: string;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

/** The server reports duplicates as skipped, so "already in" is known after. */
export default function AddToPlaylistDialog({
  kind,
  open,
  onOpenChange,
  itemId,
  itemTitle,
  restoreFocusRef,
}: AddToPlaylistDialogProps) {
  const [searchQuery, setSearchQuery] = useState("");
  const [selectedPlaylists, setSelectedPlaylists] = useState<Set<number>>(new Set());
  const [announcement, setAnnouncement] = useState("");
  // Focus waits on the title, or on "Try again", for a list that is then said.
  const [awaitsList, setAwaitsList] = useState(false);
  const [showCreate, setShowCreate] = useState(false);
  // Listed at once: the list the create form asks for again answers later.
  const [createdPlaylist, setCreatedPlaylist] = useState<PlaylistPickerRow | null>(null);
  // Where the create form returns focus: the button that opened it, or the
  // new playlist's row once that has taken the button's place.
  const createReturnRef = useRef<HTMLButtonElement | null>(null);
  const titleRef = useRef<HTMLHeadingElement | null>(null);
  const footerRef = useRef<HTMLDivElement | null>(null);
  // A refetch can take the last selected playlist away, which disables the
  // Add button under focus.
  useFocusHandoff(footerRef, titleRef);
  const queryClient = useQueryClient();
  const { addItems, itemNoun } = PLAYLIST_KINDS[kind];
  const itemLabel = capitalize(itemNoun.singular);
  const EmptyIcon = PICKER_EMPTY_ICONS[kind];

  const { data: playlists, isPending, refetch } = useQuery({
    ...playlistPickerQueryOpts(kind),
    enabled: open,
  });
  const loadFailed = playlists === null;

  // A failed refetch replaces the list in the cache, so the rows are kept here:
  // the selection stays in sight and can be taken back.
  const [lastPlaylists, setLastPlaylists] = useState<PlaylistPickerRow[]>([]);

  const listedPlaylists = (playlists ?? lastPlaylists).filter((p) => p.can_edit);
  const editablePlaylists =
    createdPlaylist && !listedPlaylists.some((p) => p.id === createdPlaylist.id)
      ? [...listedPlaylists, createdPlaylist]
      : listedPlaylists;
  const hasNoPlaylists = !loadFailed && !isPending && editablePlaylists.length === 0;
  // Only what is listed counts: a refetch can take a selected playlist away.
  const selectedIds = editablePlaylists
    .filter((p) => selectedPlaylists.has(p.id))
    .map((p) => p.id);

  const filteredPlaylists = !searchQuery.trim()
    ? editablePlaylists
    : editablePlaylists.filter((p) => p.name.toLowerCase().includes(searchQuery.toLowerCase()));
  const hasNoMatch = editablePlaylists.length > 0 && filteredPlaylists.length === 0;

  if (playlists && playlists !== lastPlaylists) {
    setLastPlaylists(playlists);
    if (awaitsList) {
      setAwaitsList(false);
      // Either empty box has its own line, which nothing older may hide.
      setAnnouncement(
        filteredPlaylists.length > 0
          ? `${pluralize(filteredPlaylists.length, "playlist")} listed.`
          : "",
      );
    }
  }

  let emptyMessage = "";
  if (hasNoPlaylists) emptyMessage = NO_PLAYLISTS_MESSAGE;
  else if (hasNoMatch) emptyMessage = NO_MATCH_MESSAGE;

  const mutation = useSessionMutation({
    networkMode: "always",
    mutationFn: (playlistIds: number[]) =>
      Promise.all(playlistIds.map((id) => addItems(id, [itemId]))),
    onSuccess: (results, playlistIds) => {
      // Refresh whatever grew before reporting: a batch can add to one playlist
      // and be refused by another.
      let totalAdded = 0;
      const grown: number[] = [];
      results.forEach((result, index) => {
        if (result.error || result.data.added === 0) return;
        totalAdded += result.data.added;
        grown.push(playlistIds[index]);
      });
      if (grown.length > 0) {
        void invalidatePlaylistContents(queryClient, kind, grown);
      }

      const failure = results.find((result): result is ApiFailureType => result.error);
      if (failure) {
        showActionFailed(`add ${itemNoun.singular} to playlists`, failure);
        return;
      }

      if (totalAdded > 0) {
        showAdded(itemLabel, `to ${pluralize(playlistIds.length, "playlist")}`);
        handleClose();
      } else {
        showInfo(`${itemLabel} already in selected playlists`);
      }
    },
    onError: () => {
      showActionFailed(`add ${itemNoun.singular} to playlists`);
    },
  });

  const handleClose = () => {
    setSearchQuery("");
    setSelectedPlaylists(new Set());
    setAnnouncement("");
    setAwaitsList(false);
    setCreatedPlaylist(null);
    onOpenChange(false);
  };

  const handleOpenChange = (next: boolean) => {
    if (next) {
      onOpenChange(true);
      return;
    }
    handleClose();
  };

  const handleSearchChange = (value: string) => {
    setSearchQuery(value);
    // Or the last selection's line would stand in for "no match".
    setAnnouncement("");
  };

  const togglePlaylist = (id: number, playlistName: string) => {
    if (mutation.isPending) return;
    // Outside the updater: React may invoke it twice, and announcing from
    // inside is a render-phase update.
    const next = new Set(selectedIds);
    const wasSelected = next.delete(id);
    if (!wasSelected) {
      next.add(id);
    }

    setSelectedPlaylists(next);
    setAnnouncement(
      wasSelected
        ? `${playlistName} deselected. ${pluralize(next.size, "playlist")} selected.`
        : `${playlistName} selected. ${pluralize(next.size, "playlist")} selected.`,
    );
  };

  // Selected, not added: the reader still sends it with the Add button.
  const handleCreated = ({ id, name }: CreatedPlaylist) => {
    const next = new Set(selectedIds).add(id);
    setCreatedPlaylist({ id, name, can_edit: true, item_count: 0 });
    setSelectedPlaylists(next);
    // The search text is out of sight in the empty state, and would hide the row.
    setSearchQuery("");
    // The toast says it was created.
    setAnnouncement(`${name} selected. ${pluralize(next.size, "playlist")} selected.`);
  };

  const handleAdd = () => {
    if (selectedIds.length === 0) return;
    mutation.mutate(selectedIds);
  };

  const handleRetry = async () => {
    setAwaitsList(true);
    // Or the same words would not be said a second time.
    setAnnouncement("");
    const { data: retried } = await refetch();
    // The alert is the one that stood there, so it says nothing by itself.
    if (!retried) setAnnouncement(LOAD_FAILED_MESSAGE);
  };
  return (
    <Dialog open={open} busy={mutation.isPending} onOpenChange={handleOpenChange}>
      {/* One card at a time: the picker is out of sight under the create
          form. transition-none, because the content's duration makes the way
          back a transition, and a row can then still be hidden in the frame
          where the form returns focus to it. */}
      <DialogContent
        className={showCreate ? "invisible transition-none" : "transition-none"}
        // The title, not Cancel: the rows are missing while the list loads,
        // and would arrive above it.
        onOpenAutoFocus={(event) => {
          // A retry that failed after the last close left its line behind.
          setAnnouncement("");
          if (!isPending) return;
          event.preventDefault();
          titleRef.current?.focus();
          setAwaitsList(true);
        }}
        onCloseAutoFocus={restoreFocusOnClose(restoreFocusRef)}
      >
        {/* Focus is elsewhere when either empty box appears, so it is said as
            well as shown. */}
        <LiveAnnouncer message={announcement || (open ? emptyMessage : "")} />
        <DialogHeader>
          {/* Focused from script, so no ring (§1.7). */}
          <DialogTitle ref={titleRef} tabIndex={-1} className="focus:outline-hidden">
            Add to Playlist
          </DialogTitle>
          <DialogDescription>Add "{itemTitle}" to one or more playlists.</DialogDescription>
        </DialogHeader>
        <PickerSearch
          long={editablePlaylists.length > 5}
          value={searchQuery}
          // Another search would hide the playlists that are being sent.
          busy={mutation.isPending}
          onChange={handleSearchChange}
        />
        {/* A failed load is not "no playlists". */}
        {loadFailed && (
          <LoadErrorAlert
            ref={handOffAlertFocus}
            message={LOAD_FAILED_MESSAGE}
            onRetry={() => void handleRetry()}
          />
        )}
        {/* Rows already read, or made here, stay listed under that alert. */}
        {(!loadFailed || editablePlaylists.length > 0) && (
          // -m-1 p-1: room for a row's focus ring inside the scroll box.
          <div className="-m-1 max-h-64 overflow-y-auto p-1">
            {isPending ? (
              <div className="flex justify-center py-8">
                <Spinner size="lg" tone="primary" />
              </div>
            ) : filteredPlaylists.length === 0 ? (
              <div className="rounded-lg border border-border/50 bg-muted/50 py-8 text-center">
                <div className="mx-auto mb-3 flex size-12 items-center justify-center rounded-full bg-linear-to-br from-muted via-muted to-primary/40">
                  <EmptyIcon className="size-5 text-primary/40" aria-hidden="true" />
                </div>
                <p className="text-muted-foreground">{emptyMessage}</p>
                {hasNoPlaylists && (
                  <Button
                    ref={createReturnRef}
                    variant="accent"
                    shape="pill"
                    onClick={() => setShowCreate(true)}
                    className="mt-4 min-h-10"
                  >
                    <Plus className="size-4 shrink-0" aria-hidden="true" />
                    New playlist
                  </Button>
                )}
              </div>
            ) : (
              <ul className="space-y-1">
                {filteredPlaylists.map((playlist) => (
                  <li key={playlist.id}>
                    {/* eslint-disable-next-line no-restricted-syntax -- the
                        whole row is the toggle: checkbox, name and count. */}
                    <button
                      ref={playlist.id === createdPlaylist?.id ? createReturnRef : undefined}
                      type="button"
                      onClick={() => togglePlaylist(playlist.id, playlist.name)}
                      aria-pressed={selectedPlaylists.has(playlist.id)}
                      aria-disabled={mutation.isPending || undefined}
                      className={`flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left ${MOTION_MICRO_COLORS_CLASS} ${FOCUS_VISIBLE_RING_CLASS} ${
                        selectedPlaylists.has(playlist.id)
                          ? "bg-primary/20 text-foreground"
                          : "text-muted-foreground hover:bg-muted"
                      } ${mutation.isPending ? BUSY_CONTROL_CLASS : ""}`}
                    >
                      <div
                        className={`flex size-5 items-center justify-center rounded-sm border ${
                          selectedPlaylists.has(playlist.id)
                            ? "border-primary bg-primary"
                            : "border-border"
                        }`}
                      >
                        {selectedPlaylists.has(playlist.id) && (
                          <Check className="size-3 text-primary-foreground" aria-hidden="true" />
                        )}
                      </div>
                      <div className="min-w-0 flex-1">
                        <p className="truncate font-medium">{playlist.name}</p>
                        <p className="text-xs text-muted-foreground">
                          {pluralize(playlist.item_count, itemNoun.singular)}
                        </p>
                      </div>
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
        {/* Not while it fades out: closing empties the selection too. */}
        <DialogFooter ref={open ? footerRef : undefined}>
          <Button variant="outline" onClick={handleClose} disabled={mutation.isPending}>
            Cancel
          </Button>
          <BusyButton
            variant="accent"
            onClick={handleAdd}
            busy={mutation.isPending}
            busyLabel="Adding..."
            disabled={selectedIds.length === 0}
          >
            {selectedIds.length === 0
              ? "Add to Playlists"
              : `Add to ${pluralize(selectedIds.length, "Playlist")}`}
          </BusyButton>
        </DialogFooter>
        {/* A dialog of its own over the picker, which keeps its state. */}
        <PlaylistFormDialog
          kind={kind}
          mode="create"
          open={showCreate}
          onOpenChange={setShowCreate}
          onCreated={handleCreated}
          restoreFocusRef={createReturnRef}
          fallbackFocusRef={titleRef}
        />
      </DialogContent>
    </Dialog>
  );
}

type PickerSearchProps = {
  /** The list is long enough to need a search. */
  long: boolean;
  value: string;
  busy: boolean;
  onChange: (value: string) => void;
};

/**
 * Once shown it stays until the picker is gone: a list that shrinks would take
 * it from under focus and leave its filter out of sight.
 */
function PickerSearch({ long, value, busy, onChange }: PickerSearchProps) {
  const [shown, setShown] = useState(false);
  if (long && !shown) setShown(true);

  if (!shown) return null;
  return (
    <Input
      type="text"
      placeholder="Search playlists..."
      aria-label="Search playlists"
      value={value}
      busy={busy}
      onChange={(e) => onChange(e.target.value)}
    />
  );
}
