import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  movieTechnicalDetailsQueryOpts,
  playbackSettingsFromResponse,
  playbackSettingsQueryOpts,
} from "@/lib/query-opts";
import {
  AUDIO_TRACK_DEFAULT_LABEL,
  AUDIO_TRACK_MODE_NOTE,
  AUDIO_TRACK_MODE_NOTE_ID,
  AUDIO_TRACK_SELECT_DEFAULT_VALUE,
  PLAYBACK_SETTINGS_SUMMARY_LOADING,
  STREAM_MODES,
  SUBTITLE_OFF_VALUE,
  SUBTITLES_NONE_LABEL,
} from "@/lib/constants";
import { preventDialogDismissIfRadixSelectContent } from "@/lib/dialog-select";
import { restoreFocusOnClose } from "@/hooks/useDialogFocusRestore";
import {
  describePlaybackExperience,
  formatPlaybackAudioLabel,
  formatSubtitleLabel,
  getAvailableModes,
  getPrimaryVideoStream,
  isBitmapSubtitleCodec,
  isUndecodableSubtitleCodec,
  resolveAudioTrackForMode,
  resolveModeForAudioTrack,
  resolvePlaybackSettings,
  type AvailableModesArgs,
} from "@/lib/playback";
import type { PlaybackSettings, StreamModeId } from "@/types/playback";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import BusyButton from "@/components/shared/BusyButton";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import { apiErrorMessage } from "@/lib/is-api-failure";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import type { RefObject } from "react";
import { usePrefersCoarsePointer } from "@/hooks/use-coarse-pointer";
import type { AudioStreamType, SubtitleType } from "@/types/movies";

type PlaybackSettingsDialogProps = {
  movieId: number;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  settings: PlaybackSettings;
  onSave: (settings: PlaybackSettings) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
  /** Increment on open so the form remounts with a fresh draft. */
  formResetKey?: number;
  description?: string;
  /** Defaults to this browser's. */
  capabilities?: AvailableModesArgs["capabilities"];
  /** Keeps the mode and subtitles of `settings` where this browser cannot play them. */
  keepsSettings?: boolean;
  saveLabel?: string;
  /** The save is on its way: the dialog stays until its caller closes it. */
  busy?: boolean;
};

type ModeOption = { id: StreamModeId; label: string };
const NO_PLAYBACK_MODES_LABEL = "No playback modes are available for this movie yet.";
const MODES_UNAVAILABLE_LABEL = "Unavailable";

type PlaybackSettingsDialogFormProps = {
  settings: PlaybackSettings;
  availableModes: ModeOption[];
  audioStreams: AudioStreamType[];
  subtitleStreams: SubtitleType[];
  isPending: boolean;
  techLoaded: boolean;
  loadError: string | null;
  onRetry: () => void;
  prefersCoarsePointer: boolean;
  description: string;
  saveLabel: string;
  busy: boolean;
  keepsSettings: boolean;
  onSave: (settings: PlaybackSettings) => void;
  onCancel: () => void;
};

function PlaybackSettingsDialogForm({
  settings,
  availableModes,
  audioStreams,
  subtitleStreams,
  isPending,
  techLoaded,
  loadError,
  onRetry,
  prefersCoarsePointer,
  description,
  saveLabel,
  busy,
  keepsSettings,
  onSave,
  onCancel,
}: PlaybackSettingsDialogFormProps) {
  // Only what was chosen here: the rest follows `settings`, which can change while
  // the dialog is open. What it shows is what it saves.
  const [chosenSource, setChosenSource] =
    useState<Pick<PlaybackSettings, "mode" | "audioTrack"> | null>(null);
  const [chosenSubtitles, setChosenSubtitles] =
    useState<Pick<PlaybackSettings, "subtitleTrack"> | null>(null);
  const isOffered = availableModes.some(option => option.id === chosenSource?.mode);
  const draft = { ...settings, ...(isOffered ? chosenSource : null), ...chosenSubtitles };
  const resolved = resolvePlaybackSettings(draft, availableModes, audioStreams, subtitleStreams);
  const mode = availableModes.length === 0 ? null : resolved.mode;
  const { audioTrack } = resolved;
  const keepsSubtitles =
    keepsSettings && draft.subtitleTrack !== null && draft.subtitleTrack < subtitleStreams.length;
  const subtitleTrack = keepsSubtitles ? draft.subtitleTrack : resolved.subtitleTrack;
  const loadingSelectsDisabled = !techLoaded;
  const modeSelectDisabled = loadingSelectsDisabled || availableModes.length === 0;
  const audioSelectDisabled = loadingSelectsDisabled || availableModes.length === 0;
  const canSave = mode !== null;
  let modePlaceholder = NO_PLAYBACK_MODES_LABEL;
  if (loadError) {
    modePlaceholder = MODES_UNAVAILABLE_LABEL;
  } else if (isPending && !techLoaded) {
    modePlaceholder = PLAYBACK_SETTINGS_SUMMARY_LOADING;
  }

  const handleSave = () => {
    if (!mode) return;
    onSave({ mode, audioTrack, subtitleTrack });
  };

  // Direct play delivers only the first audio track: the touched control wins.
  const handleModeChange = (next: StreamModeId) => {
    setChosenSource({ mode: next, audioTrack: resolveAudioTrackForMode(next, audioTrack) });
  };

  const handleAudioTrackChange = (next: number) => {
    if (mode === null) return;

    setChosenSource({ mode: resolveModeForAudioTrack(mode, next), audioTrack: next });
  };

  const showAudioTrackNote =
    availableModes.some(m => m.id === "direct") && mode === "remux" && audioTrack !== 0;
  const audioTrackNoteId = showAudioTrackNote ? AUDIO_TRACK_MODE_NOTE_ID : undefined;

  const summaryText =
    isPending && !techLoaded
      ? PLAYBACK_SETTINGS_SUMMARY_LOADING
      : mode === null
        ? NO_PLAYBACK_MODES_LABEL
        : describePlaybackExperience(mode, audioStreams[audioTrack], audioTrack);
  return (
    <>
      <DialogHeader>
        <DialogTitle>Playback Settings</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
      </DialogHeader>
      <div className="space-y-5">
        <div className="space-y-2">
          <Label htmlFor="playback-mode">Playback</Label>
          <PlaybackSelect
            id="playback-mode"
            native={prefersCoarsePointer}
            value={mode}
            onChange={v => handleModeChange(v as StreamModeId)}
            disabled={modeSelectDisabled}
            aria-describedby={audioTrackNoteId}
            placeholder={modePlaceholder}
            options={availableModes.map(m => ({ value: m.id, label: m.label }))}
          />
        </div>
        <div className="space-y-2">
          <Label htmlFor="audio-track">Audio Track</Label>
          <PlaybackSelect
            id="audio-track"
            native={prefersCoarsePointer}
            value={String(audioTrack)}
            onChange={v => handleAudioTrackChange(Number(v))}
            disabled={audioSelectDisabled}
            aria-describedby={audioTrackNoteId}
            options={
              audioStreams.length > 0
                ? audioStreams.map((stream, index) => ({
                    key: stream.id,
                    value: String(index),
                    label: formatPlaybackAudioLabel(stream, index),
                  }))
                : [{ value: AUDIO_TRACK_SELECT_DEFAULT_VALUE, label: AUDIO_TRACK_DEFAULT_LABEL }]
            }
          />
          {showAudioTrackNote ? (
            <p id={AUDIO_TRACK_MODE_NOTE_ID} className="text-xs text-muted-foreground">
              {AUDIO_TRACK_MODE_NOTE}
            </p>
          ) : null}
        </div>
        <div className="space-y-2">
          <Label htmlFor="subtitles">Subtitles</Label>
          <PlaybackSelect
            id="subtitles"
            native={prefersCoarsePointer}
            value={subtitleTrack === null ? SUBTITLE_OFF_VALUE : String(subtitleTrack)}
            onChange={v =>
              setChosenSubtitles({ subtitleTrack: v === SUBTITLE_OFF_VALUE ? null : Number(v) })
            }
            disabled={loadingSelectsDisabled}
            options={[
              { value: SUBTITLE_OFF_VALUE, label: SUBTITLES_NONE_LABEL },
              ...subtitleStreams.map((stream, index) => {
                const bitmap = isBitmapSubtitleCodec(stream.codec);
                const undecodable = isUndecodableSubtitleCodec(stream.codec);
                let label = formatSubtitleLabel(stream, index);
                if (bitmap) label += " (image-based)";
                if (undecodable) label += " (not supported)";
                return {
                  key: stream.id,
                  value: String(index),
                  label,
                  disabled: bitmap || undecodable,
                };
              }),
            ]}
          />
        </div>
      </div>
      {loadError ? (
        <LoadErrorAlert message={loadError} onRetry={onRetry} />
      ) : (
        <p className="mt-1 text-sm/relaxed text-muted-foreground" aria-live="polite">
          {summaryText}
        </p>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onCancel} disabled={busy}>Cancel</Button>
        <BusyButton
          variant="accent"
          onClick={handleSave}
          busy={busy}
          busyLabel="Saving…"
          disabled={!canSave}
        >
          {saveLabel}
        </BusyButton>
      </DialogFooter>
    </>
  );
}

type PlaybackSelectProps = {
  id: string;
  /** A touch device gets the platform's own picker. */
  native: boolean;
  /** Null while nothing is chosen: the placeholder shows. */
  value: string | null;
  onChange: (value: string) => void;
  disabled: boolean;
  /** `key` when the value is a position: a replaced stream is a new option. */
  options: { key?: number; value: string; label: string; disabled?: boolean }[];
  placeholder?: string;
  "aria-describedby"?: string;
};

function PlaybackSelect({
  id,
  native,
  value,
  onChange,
  disabled,
  options,
  placeholder,
  ...described
}: PlaybackSelectProps) {
  if (native) {
    return (
      <NativeSelect
        id={id}
        value={value ?? ""}
        onChange={e => onChange(e.target.value)}
        disabled={disabled}
        {...described}
      >
        {options.length === 0 && <option value="">{placeholder}</option>}
        {options.map(option => (
          <option key={option.key ?? option.value} value={option.value} disabled={option.disabled}>
            {option.label}
          </option>
        ))}
      </NativeSelect>
    );
  }
  return (
    <Select value={value ?? undefined} onValueChange={onChange} disabled={disabled}>
      <SelectTrigger id={id} {...described}>
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent>
        {options.map(option => (
          <SelectItem key={option.key ?? option.value} value={option.value} disabled={option.disabled}>
            {option.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

export default function PlaybackSettingsDialog({
  movieId,
  open,
  onOpenChange,
  settings,
  onSave,
  restoreFocusRef,
  formResetKey = 0,
  description = "Choose how the movie is prepared for your browser and which soundtrack to use.",
  capabilities,
  keepsSettings = false,
  saveLabel = "Done",
  busy = false,
}: PlaybackSettingsDialogProps) {
  const prefersCoarsePointer = usePrefersCoarsePointer();

  const { data, isPending, refetch } = useQuery(movieTechnicalDetailsQueryOpts(movieId));
  const loadError = data?.error
    ? apiErrorMessage(data, "The movie's technical details could not be loaded.")
    : null;
  const { data: playbackSettingsData } = useQuery(playbackSettingsQueryOpts());
  const maxTranscodeHeight =
    playbackSettingsFromResponse(playbackSettingsData)?.max_transcode_height;
  const audioStreams = data?.data?.audio_streams ?? [];
  const subtitleStreams = data?.data?.subtitles ?? [];
  const techLoaded = Boolean(data?.data);
  const videoStreams = data?.data?.video_streams ?? [];

  const primaryVideo = getPrimaryVideoStream(videoStreams);
  const mimeType = data?.data?.movie?.mime_type;
  // Without codec info getAvailableModes offers every mode.
  const playableModes = techLoaded
    ? getAvailableModes({
        video: primaryVideo,
        videoStreamsLoaded: true,
        audioStreams,
        mimeType,
        maxTranscodeHeight,
        capabilities,
      })
    : [];

  const keptMode =
    keepsSettings && techLoaded && !playableModes.some(mode => mode.id === settings.mode)
      ? STREAM_MODES.filter(mode => mode.id === settings.mode)
      : [];
  const availableModes = [...keptMode, ...playableModes];

  // A draft counts the tracks of one file: those of another begin a new one.
  const tracksKey = [...audioStreams, "/", ...subtitleStreams]
    .map(stream => (typeof stream === "string" ? stream : stream.id))
    .join();
  const dialogFormKey = `${movieId}-${formResetKey}-${techLoaded ? tracksKey : "loading"}`;
  return (
    <Dialog open={open} busy={busy} onOpenChange={onOpenChange}>
      <DialogContent
        elevation="floating"
        onPointerDownOutside={preventDialogDismissIfRadixSelectContent}
        onInteractOutside={preventDialogDismissIfRadixSelectContent}
        onCloseAutoFocus={restoreFocusOnClose(restoreFocusRef)}
      >
        <PlaybackSettingsDialogForm
          key={dialogFormKey}
          settings={settings}
          availableModes={availableModes}
          audioStreams={audioStreams}
          subtitleStreams={subtitleStreams}
          isPending={isPending}
          techLoaded={techLoaded}
          loadError={loadError}
          onRetry={() => void refetch()}
          prefersCoarsePointer={prefersCoarsePointer}
          description={description}
          saveLabel={saveLabel}
          busy={busy}
          keepsSettings={keepsSettings}
          onSave={onSave}
          onCancel={() => onOpenChange(false)}
        />
        </DialogContent>
    </Dialog>
  );
}
