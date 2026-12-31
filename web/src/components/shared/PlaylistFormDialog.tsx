import { useState, type RefObject } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { useRouter } from "@tanstack/react-router";
import {
  showCreated,
  showUpdated,
  showActionFailed,
  showValidationError,
} from "@/lib/toast-helpers";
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
import { Textarea } from "@/components/ui/textarea";
import { Label } from "@/components/ui/label";
import BusyButton from "@/components/shared/BusyButton";
import {
  PLAYLIST_KINDS,
  type CreatedPlaylist,
  type EditablePlaylist,
  type PlaylistKind,
} from "@/lib/playlist-kinds";
import { unwrapString, unwrapStringOrUndefined } from "@/lib/nullable";
import { playlistFieldsError } from "@/lib/form-validation";
import { restoreFocusOnClose } from "@/hooks/useDialogFocusRestore";
import { sessionEndedSince, sessionStamp } from "@/lib/session";

type CreateModeProps = {
  mode: "create";
  playlist?: never;
  /** Called with the server's playlist before the dialog closes. */
  onCreated?: (playlist: CreatedPlaylist) => void;
};

type EditModeProps = { mode: "edit"; playlist: EditablePlaylist; onCreated?: never };

type PlaylistFormDialogProps = {
  kind: PlaylistKind;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
  /** Takes focus when what opened the dialog is gone by the time it closes. */
  fallbackFocusRef?: RefObject<HTMLElement | null>;
} & (CreateModeProps | EditModeProps);

const DIALOG_CONFIG = {
  create: {
    title: "Create New Playlist",
    submitText: "Create Playlist",
    pendingText: "Creating...",
    successMessage: "Playlist created",
    errorMessage: "Failed to create playlist",
  },
  edit: {
    title: "Edit Playlist",
    submitText: "Save Changes",
    pendingText: "Saving...",
    successMessage: "Playlist updated",
    errorMessage: "Failed to update playlist",
  },
} as const;

export default function PlaylistFormDialog(props: PlaylistFormDialogProps) {
  const { kind, open, onOpenChange, mode, restoreFocusRef, fallbackFocusRef } = props;

  // Remounts the form when the edited playlist changes.
  const formKey = mode === "edit" ? props.playlist.id : "create";
  return (
    open && (
      <PlaylistForm
        key={formKey}
        kind={kind}
        mode={mode}
        playlist={mode === "edit" ? props.playlist : undefined}
        onCreated={props.onCreated}
        onOpenChange={onOpenChange}
        restoreFocusRef={restoreFocusRef}
        fallbackFocusRef={fallbackFocusRef}
      />
    )
  );
}

type PlaylistFormProps = {
  kind: PlaylistKind;
  mode: "create" | "edit";
  playlist?: EditablePlaylist;
  onCreated?: (playlist: CreatedPlaylist) => void;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
  fallbackFocusRef?: RefObject<HTMLElement | null>;
};

function PlaylistForm({
  kind,
  mode,
  playlist,
  onCreated,
  onOpenChange,
  restoreFocusRef,
  fallbackFocusRef,
}: PlaylistFormProps) {
  const config = DIALOG_CONFIG[mode];
  const api = PLAYLIST_KINDS[kind];
  const queryClient = useQueryClient();
  const router = useRouter();

  const [name, setName] = useState(playlist?.name ?? "");
  const [description, setDescription] = useState(() => unwrapString(playlist?.description) ?? "");

  const createMutation = useSessionMutation({
    networkMode: "always",
    mutationFn: () =>
      api.create({
        name: name.trim(),
        description: description.trim() || undefined,
        is_public: false,
      }),
    onSuccess: (data) => {
      if (data.error) {
        showActionFailed("create playlist", data);
        return;
      }
      void queryClient.invalidateQueries({ queryKey: [api.listKey] });
      showCreated("Playlist", `"${name}" has been created successfully.`);
      onCreated?.(data.data.playlist);
      handleClose();
    },
    onError: () => {
      showActionFailed("create playlist");
    },
  });

  const updateMutation = useSessionMutation({
    networkMode: "always",
    mutationFn: () => {
      if (!playlist) throw new Error("Playlist is required for edit mode");
      // PUT replaces every field: leaving the cover out would clear it.
      return api.update(playlist.id, {
        name: name.trim(),
        description: description.trim() || undefined,
        cover_image: unwrapStringOrUndefined(playlist.cover_image),
        is_public: playlist.is_public,
      });
    },
    onSuccess: async (data) => {
      if (data.error) {
        showActionFailed("update playlist", data);
        return;
      }
      void queryClient.invalidateQueries({ queryKey: [api.listKey] });
      showUpdated("Playlist");
      onOpenChange(false);
      if (playlist) {
        // The page's head reads the name from loader data, so reload that route
        // after the details refetch for the tab title to follow a rename.
        const session = sessionStamp();
        await queryClient.invalidateQueries({ queryKey: [api.detailsKey, playlist.id] });
        if (sessionEndedSince(session)) return;
        await router.invalidate({ filter: match => match.routeId === api.routeId });
      }
    },
    onError: () => {
      showActionFailed("update playlist");
    },
  });

  const mutation = mode === "create" ? createMutation : updateMutation;

  const handleClose = () => {
    setName("");
    setDescription("");
    onOpenChange(false);
  };

  const handleSubmit = (e: React.SubmitEvent) => {
    e.preventDefault();
    if (mutation.isPending) return;

    const fieldsError = playlistFieldsError(name, description);
    if (fieldsError) {
      showValidationError(fieldsError);
      return;
    }

    mutation.mutate();
  };

  const inputIdPrefix = mode === "edit" ? "edit-" : "";
  const descriptionId = `${inputIdPrefix}playlist-description`;
  const descriptionLabelId = `${descriptionId}-label`;
  return (
    <Dialog open busy={mutation.isPending} onOpenChange={onOpenChange}>
      <DialogContent onCloseAutoFocus={restoreFocusOnClose(restoreFocusRef, fallbackFocusRef)}>
        <DialogHeader>
          <DialogTitle>{config.title}</DialogTitle>
          <DialogDescription>
            {mode === "create" ? api.createDescription : "Update the playlist details."}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor={`${inputIdPrefix}playlist-name`}>
              Name <span className="text-primary">*</span>
            </Label>
            <Input
              id={`${inputIdPrefix}playlist-name`}
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="My Playlist"
              busy={mutation.isPending}
              autoComplete="off"
              autoFocus
            />
          </div>
          <div className="space-y-2">
            <Label id={descriptionLabelId} htmlFor={descriptionId}>
              Description{" "}
              <span className="text-sm text-muted-foreground">(optional)</span>
            </Label>
            <Textarea
              id={descriptionId}
              aria-labelledby={descriptionLabelId}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="Add a description..."
              rows={3}
              className="resize-none"
              busy={mutation.isPending}
            />
          </div>
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={mutation.isPending}
            >
              Cancel
            </Button>
            <BusyButton
              type="submit"
              variant="accent"
              busy={mutation.isPending}
              busyLabel={config.pendingText}
              disabled={!name.trim()}
            >
              {config.submitText}
            </BusyButton>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
