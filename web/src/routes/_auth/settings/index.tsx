import { createFileRoute } from "@tanstack/react-router";
import {
  notifyManager,
  queryOptions,
  skipToken,
  useIsMutating,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { restoreOptimistic, writeOptimistically } from "@/lib/optimistic";
import { useId, useRef, useState, useTransition } from "react";
import type { ReactNode, SubmitEvent } from "react";
import {
  Activity,
  Disc3,
  Download,
  Eye,
  EyeOff,
  FolderCog,
  Gauge,
  Globe,
  HardDrive,
  KeyRound,
} from "lucide-react";
import { Card, CardContent } from "@/components/ui/card";
import ConfirmDialog from "@/components/shared/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { FieldHint } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import SettingsCardHeader from "@/components/settings/SettingsCardHeader";
import SwitchField from "@/components/settings/SwitchField";
import SettingsErrorCard from "@/components/settings/SettingsErrorCard";
import SettingsLoadingCard from "@/components/settings/SettingsLoadingCard";
import SettingsPage from "@/components/settings/SettingsPage";
import SettingsSaveBar from "@/components/settings/SettingsSaveBar";
import { useIsMiniPlayerVisible } from "@/hooks/useIsMiniPlayerVisible";
import {
  MINI_PLAYER_CLEARANCE_BOTTOM_CLASS,
  MOTION_SETTINGS_SURFACE_CLASS,
} from "@/lib/constants";
import { updateGeneralSettings } from "@/lib/api";
import { invalidateArtworkQueries } from "@/lib/library-cache";
import { trimmedOrNull } from "@/lib/nullable";
import {
  albumSearchStatusQueryOpts,
  generalSettingsQueryOpts,
  spotifyStatusQueryOpts,
} from "@/lib/query-opts";
import { describedBy } from "@/lib/utils";
import {
  showActionFailed,
  showSuccess,
} from "@/lib/toast-helpers";
import type { GeneralSettingsType, UpdateGeneralSettingsRequest } from "@/types/settings";
import { routeHead } from "@/lib/route-head";
import { apiErrorMessage } from "@/lib/is-api-failure";

const GENERAL_SETTINGS_HEAD = routeHead("General Settings");

export const Route = createFileRoute("/_auth/settings/")({
  head: () => GENERAL_SETTINGS_HEAD,
  component: GeneralSettings,
});

type SecretField =
  | "tmdb_key"
  | "spotify_client_id"
  | "spotify_client_secret"
  | "theaudiodb_key"
  | "fanarttv_key";

function formFromSettings(
  settings: GeneralSettingsType,
): UpdateGeneralSettingsRequest {
  return {
    tmdb_key: settings.tmdb_key ?? "",
    spotify_client_id: settings.spotify_client_id ?? "",
    spotify_client_secret: settings.spotify_client_secret ?? "",
    enable_apple_lookups: settings.enable_apple_lookups,
    enable_musicbrainz: settings.enable_musicbrainz,
    musicbrainz_url: settings.musicbrainz_url,
    theaudiodb_key: settings.theaudiodb_key ?? "",
    fanarttv_key: settings.fanarttv_key ?? "",
    enable_watcher: settings.enable_watcher,
    download_images: settings.download_images,
    static_dir: settings.static_dir,
    transcode_dir: settings.transcode_dir,
  };
}

type ValidatedField = "static_dir" | "transcode_dir" | "musicbrainz_url";

/**
 * A save the server refused. The form that sent it may have unmounted while
 * it was pending (a tab round trip), and a form mounted since holds the
 * optimistic copy as its saved state, so the refusal is recorded where
 * whichever form is mounted when it lands can see it.
 */
type RefusedSave = {
  id: number;
  message: string;
  field: ValidatedField | null;
  /** Whether the rollback changed the cached settings at all. */
  rollsBack: boolean;
};

// Every mounted form sees a save in flight, including one mounted after it
// started (a tab round trip): its fields stay read-only until it lands, so
// no second save can overlap the first.
const SAVE_GENERAL_SETTINGS_KEY = ["save-general-settings"] as const;

const refusedSaveQueryOpts = () =>
  queryOptions<RefusedSave>({
    queryKey: ["general-settings-refused-save"],
    queryFn: skipToken,
    staleTime: Infinity,
  });

function fieldFromSettingsError(message: string): ValidatedField | null {
  const normalized = message.toLowerCase();
  if (normalized.includes("musicbrainz url")) return "musicbrainz_url";
  if (normalized.includes("static directory")) return "static_dir";
  if (normalized.includes("transcode directory")) return "transcode_dir";
  return null;
}

function formsMatchSettings(
  form: UpdateGeneralSettingsRequest,
  settings: GeneralSettingsType,
) {
  const settingsForm = formFromSettings(settings);
  return (
    form.tmdb_key === settingsForm.tmdb_key &&
    form.spotify_client_id === settingsForm.spotify_client_id &&
    form.spotify_client_secret === settingsForm.spotify_client_secret &&
    form.enable_apple_lookups === settingsForm.enable_apple_lookups &&
    form.enable_musicbrainz === settingsForm.enable_musicbrainz &&
    form.musicbrainz_url === settingsForm.musicbrainz_url &&
    form.theaudiodb_key === settingsForm.theaudiodb_key &&
    form.fanarttv_key === settingsForm.fanarttv_key &&
    form.enable_watcher === settingsForm.enable_watcher &&
    form.download_images === settingsForm.download_images &&
    form.static_dir === settingsForm.static_dir &&
    form.transcode_dir === settingsForm.transcode_dir
  );
}

function GeneralSettings() {
  const { data, isLoading } = useQuery(generalSettingsQueryOpts());

  const settings =
    data?.error === false && data.data?.settings ? data.data.settings : null;

  if (isLoading) {
    return <SettingsLoadingCard label="Loading general settings..." />;
  }

  if (data?.error) {
    return (
      <SettingsErrorCard
        title="Settings unavailable"
        message={apiErrorMessage(data, "Failed to load general settings.")}
      />
    );
  }

  if (!settings) {
    return null;
  }

  return <GeneralSettingsForm settings={settings} />;
}

type GeneralSettingsFormProps = {
  settings: GeneralSettingsType;
};

function GeneralSettingsForm({ settings }: GeneralSettingsFormProps) {
  const queryClient = useQueryClient();
  const isMiniPlayerVisible = useIsMiniPlayerVisible();
  const tmdbKeyId = useId();
  const spotifyClientIdId = useId();
  const spotifyClientSecretId = useId();
  const appleLookupsId = useId();
  const musicBrainzId = useId();
  const musicBrainzUrlId = useId();
  const audioDBKeyId = useId();
  const fanartKeyId = useId();
  const staticDirId = useId();
  const transcodeDirId = useId();
  const enableWatcherId = useId();
  const downloadImagesId = useId();
  const statusId = useId();

  const [form, setForm] = useState<UpdateGeneralSettingsRequest>(() =>
    formFromSettings(settings),
  );
  const [syncedSettings, setSyncedSettings] = useState(settings);
  const [validationMessage, setValidationMessage] = useState("");
  const [validationField, setValidationField] = useState<string | null>(null);
  const [confirmingImageRemoval, setConfirmingImageRemoval] = useState(false);
  // A refused save rolls the cache back to what it held before. The form
  // matches the optimistic copy it is synced to, so it would read as clean
  // and follow the rollback, losing the edits the server refused. A refusal
  // recorded before this form mounted is not this form's to handle.
  const { data: refusedSave } = useQuery(refusedSaveQueryOpts());
  const [handledRefusal, setHandledRefusal] = useState(
    () => refusedSave?.id ?? 0,
  );
  const [keepEditsThroughRollback, setKeepEditsThroughRollback] =
    useState(false);
  // Closing the confirmation returns focus to what submitted the form, or,
  // once a successful save has disabled Save, to the switch it was about.
  const imageRemovalReturnRef = useRef<HTMLElement | null>(null);
  const downloadImagesSwitchRef = useRef<HTMLButtonElement>(null);
  const [, startTransition] = useTransition();

  const isDirty = !formsMatchSettings(form, syncedSettings);

  if (refusedSave && refusedSave.id !== handledRefusal) {
    setHandledRefusal(refusedSave.id);
    // The server names the directory it refused; that field is marked as
    // the form's own validation would mark it. Every form is read-only while
    // the save is in flight, so the refused value is still the one shown.
    if (refusedSave.field) {
      setValidationMessage(refusedSave.message);
      setValidationField(refusedSave.field);
    }
    // The rollback lands with the refusal or after it, never before (they
    // are written in one notification), and the sync below adopts it
    // without following it.
    if (refusedSave.rollsBack) setKeepEditsThroughRollback(true);
  } else if (settings !== syncedSettings) {
    const formIsClean = !isDirty;
    setSyncedSettings(settings);
    if (keepEditsThroughRollback) {
      setKeepEditsThroughRollback(false);
    } else if (formIsClean) {
      setForm(formFromSettings(settings));
      setValidationMessage("");
      setValidationField(null);
    }
  }

  const settingsKey = generalSettingsQueryOpts().queryKey;
  // Rolls the optimistic copy back and records the refusal, both in one
  // notification so the mounted form sees them in the same render.
  const refuse = (
    message: string,
    snapshot: Parameters<typeof restoreOptimistic>[2],
  ) => {
    notifyManager.batch(() => {
      const before = queryClient.getQueryData(settingsKey);
      restoreOptimistic(queryClient, settingsKey, snapshot);
      const refusedKey = refusedSaveQueryOpts().queryKey;
      queryClient.setQueryData(refusedKey, {
        id: (queryClient.getQueryData(refusedKey)?.id ?? 0) + 1,
        message,
        field: fieldFromSettingsError(message),
        rollsBack: queryClient.getQueryData(settingsKey) !== before,
      });
    });
  };
  const savePending =
    useIsMutating({ mutationKey: SAVE_GENERAL_SETTINGS_KEY, exact: true }) > 0;
  const updateMutation = useSessionMutation({
    mutationKey: SAVE_GENERAL_SETTINGS_KEY,
    mutationFn: updateGeneralSettings,
    onMutate: (nextSettings, _context, session) =>
      writeOptimistically(queryClient, settingsKey, session, previous =>
        previous?.error === false
          ? {
              ...previous,
              data: {
                ...previous.data,
                settings: {
                  ...previous.data.settings,
                  tmdb_key: trimmedOrNull(nextSettings.tmdb_key),
                  spotify_client_id: trimmedOrNull(
                    nextSettings.spotify_client_id,
                  ),
                  spotify_client_secret: trimmedOrNull(
                    nextSettings.spotify_client_secret,
                  ),
                  enable_apple_lookups: nextSettings.enable_apple_lookups,
                  enable_musicbrainz: nextSettings.enable_musicbrainz,
                  musicbrainz_url: nextSettings.musicbrainz_url,
                  theaudiodb_key: trimmedOrNull(nextSettings.theaudiodb_key),
                  fanarttv_key: trimmedOrNull(nextSettings.fanarttv_key),
                  enable_watcher: nextSettings.enable_watcher,
                  download_images: nextSettings.download_images,
                  static_dir: nextSettings.static_dir,
                  transcode_dir: nextSettings.transcode_dir,
                },
              },
            }
          : previous,
      ),
    onSuccess: (res, _nextSettings, snapshot) => {
      if (res.error) {
        refuse(apiErrorMessage(res, "Failed to save settings."), snapshot);
        showActionFailed("save settings", res);
        return;
      }

      // The PUT answers with the saved settings, so the cache takes them
      // as they are rather than refetching.
      queryClient.setQueryData(settingsKey, {
        error: false,
        message: res.message,
        data: {
          settings: res.data.settings,
        },
      });

      // The server points the images back at their providers before it
      // answers a save that stops serving its downloaded copies, so the
      // cached library pages refetch them.
      const previous =
        snapshot?.previous?.error === false
          ? snapshot.previous.data.settings
          : null;
      const saved = res.data.settings;
      const dropsCopies =
        previous?.download_images === true &&
        (!saved.download_images || saved.static_dir !== previous.static_dir);
      if (dropsCopies) {
        invalidateArtworkQueries(queryClient);
      }
      // Searches read the saved settings at once, so the request menus ask
      // again whether they are available: Request Track needs Spotify, and
      // Request Album MusicBrainz or Spotify.
      const spotifyChanged =
        previous?.spotify_client_id !== saved.spotify_client_id ||
        previous?.spotify_client_secret !== saved.spotify_client_secret;
      if (spotifyChanged) {
        void queryClient.invalidateQueries({ queryKey: spotifyStatusQueryOpts().queryKey });
      }
      if (spotifyChanged || previous?.enable_musicbrainz !== saved.enable_musicbrainz) {
        void queryClient.invalidateQueries({ queryKey: albumSearchStatusQueryOpts().queryKey });
      }

      if (res.data.restart_required) {
        showSuccess(
          "Settings saved",
          "Restart Igloo to apply service and path changes everywhere.",
        );
        return;
      }

      showSuccess("Settings saved");
    },
    onError: (_error, _nextSettings, snapshot) => {
      refuse("An unexpected error occurred.", snapshot);
      showActionFailed("save settings", "An unexpected error occurred");
    },
  });

  const handleSecretChange = (field: SecretField, value: string) => {
    setForm(current => ({ ...current, [field]: value }));
  };

  // Editing the flagged field drops its error, including when the edit
  // restores the saved value and leaves Reset with nothing to do.
  const clearFieldError = (field: string) => {
    if (validationField !== field) return;
    setValidationField(null);
    setValidationMessage("");
  };

  const handleTextChange = (
    field: ValidatedField,
    value: string,
  ) => {
    setForm(current => ({ ...current, [field]: value }));
    clearFieldError(field);
  };

  const handleToggleChange = (
    field:
      | "enable_watcher"
      | "download_images"
      | "enable_apple_lookups"
      | "enable_musicbrainz",
    value: boolean,
  ) => {
    startTransition(() => {
      setForm(current => ({ ...current, [field]: value }));
    });
  };

  const resetForm = () => {
    setForm(formFromSettings(syncedSettings));
    setValidationMessage("");
    setValidationField(null);
  };

  const validateForm = (): { field: string | null; message: string } => {
    if (form.static_dir.trim() === "") {
      return { field: "static_dir", message: "Static directory is required." };
    }

    if (form.transcode_dir.trim() === "") {
      return {
        field: "transcode_dir",
        message: "Transcode directory is required.",
      };
    }

    if (!isHttpAddress(form.musicbrainz_url.trim())) {
      return {
        field: "musicbrainz_url",
        message: "MusicBrainz URL must be an http or https address.",
      };
    }

    return { field: null, message: "" };
  };

  const saveForm = () => {
    updateMutation.mutate(
      {
        ...form,
        tmdb_key: form.tmdb_key.trim(),
        spotify_client_id: form.spotify_client_id.trim(),
        spotify_client_secret: form.spotify_client_secret.trim(),
        musicbrainz_url: form.musicbrainz_url.trim(),
        theaudiodb_key: form.theaudiodb_key.trim(),
        fanarttv_key: form.fanarttv_key.trim(),
        static_dir: form.static_dir.trim(),
        transcode_dir: form.transcode_dir.trim(),
      },
      { onSettled: () => setConfirmingImageRemoval(false) },
    );
  };

  const handleSubmit = (event: SubmitEvent<HTMLFormElement>) => {
    event.preventDefault();
    // Enter in a read-only field still submits.
    if (savePending) return;
    const { field, message } = validateForm();
    if (message) {
      setValidationMessage(message);
      setValidationField(field);
      if (field) {
        (event.currentTarget.elements.namedItem(field) as HTMLElement | null)?.focus();
      }
      return;
    }

    setValidationMessage("");
    setValidationField(null);
    // The server deletes the downloaded artwork when downloads are turned
    // off, so that save waits for a confirmation.
    const turnsDownloadsOff =
      syncedSettings.download_images && !form.download_images;
    if (turnsDownloadsOff) {
      const submitter = event.nativeEvent.submitter;
      imageRemovalReturnRef.current =
        submitter ?? (document.activeElement as HTMLElement | null);
      setConfirmingImageRemoval(true);
      return;
    }
    saveForm();
  };

  return (
    // Deliberately one form with a single "Save Settings" action. Its masked
    // API-key fields (type="password" in SecretInput) trip Chrome's
    // password-manager "multiple forms" heuristic (a benign verbose advisory,
    // not an error); splitting the form would break the single-save UX.
    <SettingsPage as="form" onSubmit={handleSubmit} noValidate>
      <Card
        className={MOTION_SETTINGS_SURFACE_CLASS}
      >
        <SettingsCardHeader
          icon={Gauge}
          title="Application behavior"
          description="Control background services and metadata handling."
        />
        <CardContent className="grid gap-4 @2xl:grid-cols-2">
          <SwitchField
            id={enableWatcherId}
            label="Library watcher"
            description="Apply added, changed, and removed library files as they happen."
            checked={form.enable_watcher}
            onCheckedChange={checked =>
              handleToggleChange("enable_watcher", checked)
            }
            icon={
              <Activity
                className="size-5 text-success"
                aria-hidden="true"
              />
            }
            disabled={savePending}
          />
          <SwitchField
            ref={downloadImagesSwitchRef}
            id={downloadImagesId}
            label="Download images"
            description="Save library artwork in the static directory and serve it from there. Turning this off deletes the saved images."
            checked={form.download_images}
            onCheckedChange={checked =>
              handleToggleChange("download_images", checked)
            }
            icon={
              <Download className="size-5 text-primary" aria-hidden="true" />
            }
            disabled={savePending}
          />
        </CardContent>
      </Card>

      <Card
        className={MOTION_SETTINGS_SURFACE_CLASS}
      >
        <SettingsCardHeader
          icon={HardDrive}
          title="Local storage"
          description="Configure application-owned storage outside media libraries."
        />
        <CardContent className="grid gap-5 @2xl:grid-cols-2">
          <PathInput
            id={staticDirId}
            name="static_dir"
            label="Static directory"
            value={form.static_dir}
            onChange={value => handleTextChange("static_dir", value)}
            disabled={savePending}
            icon={<FolderCog className="size-4" aria-hidden="true" />}
            required
            invalid={validationField === "static_dir"}
            statusId={statusId}
          />
          <PathInput
            id={transcodeDirId}
            name="transcode_dir"
            label="Transcode directory"
            value={form.transcode_dir}
            onChange={value => handleTextChange("transcode_dir", value)}
            disabled={savePending}
            icon={<HardDrive className="size-4" aria-hidden="true" />}
            required
            invalid={validationField === "transcode_dir"}
            statusId={statusId}
          />
        </CardContent>
      </Card>

      <Card
        className={MOTION_SETTINGS_SURFACE_CLASS}
      >
        <SettingsCardHeader
          icon={KeyRound}
          title="External services"
          description="Manage the services and credentials used for metadata."
        />
        <CardContent className="divide-y divide-border/50">
          <ServiceSection title="TMDB">
            <SecretInput
              id={tmdbKeyId}
              name="tmdb_key"
              label="TMDB API key"
              value={form.tmdb_key}
              onChange={value => handleSecretChange("tmdb_key", value)}
              disabled={savePending}
            />
          </ServiceSection>
          <ServiceSection title="Apple Music">
            <SwitchField
              id={appleLookupsId}
              label="Apple Music lookups"
              description="Match albums from iTunes purchases against the Apple Music catalog during music scans. No account needed; applies from the next scan."
              checked={form.enable_apple_lookups}
              onCheckedChange={checked =>
                handleToggleChange("enable_apple_lookups", checked)
              }
              icon={<Disc3 className="size-5 text-primary" aria-hidden="true" />}
              disabled={savePending}
            />
          </ServiceSection>
          <ServiceSection title="MusicBrainz">
            <SwitchField
              id={musicBrainzId}
              label="MusicBrainz lookups"
              description="Find each album's release and each artist on MusicBrainz after music scans, at most one request a second, with covers from the Cover Art Archive and artist photos and biographies from TheAudioDB. Request Album searches it too. No account needed."
              checked={form.enable_musicbrainz}
              onCheckedChange={checked =>
                handleToggleChange("enable_musicbrainz", checked)
              }
              icon={<Disc3 className="size-5 text-primary" aria-hidden="true" />}
              disabled={savePending}
            />
            <TextInput
              id={musicBrainzUrlId}
              name="musicbrainz_url"
              label="MusicBrainz server"
              hint="Advanced: the address of a MusicBrainz mirror to read instead of https://musicbrainz.org. A mirror is read without the one-second spacing."
              value={form.musicbrainz_url}
              onChange={value => handleTextChange("musicbrainz_url", value)}
              disabled={savePending}
              icon={<Globe className="size-4" aria-hidden="true" />}
              inputMode="url"
              required
              invalid={validationField === "musicbrainz_url"}
              statusId={statusId}
            />
          </ServiceSection>
          <ServiceSection title="TheAudioDB">
            <SecretInput
              id={audioDBKeyId}
              name="theaudiodb_key"
              label="TheAudioDB API key"
              hint="Optional: a personal key allows more lookups a minute. Leave blank to use the free public key."
              value={form.theaudiodb_key}
              onChange={value => handleSecretChange("theaudiodb_key", value)}
              disabled={savePending}
            />
          </ServiceSection>
          <ServiceSection title="fanart.tv">
            <SecretInput
              id={fanartKeyId}
              name="fanarttv_key"
              label="fanart.tv API key"
              hint="Optional: adds the album covers, artist photos and backgrounds the free services lack. Leave blank to skip fanart.tv."
              value={form.fanarttv_key}
              onChange={value => handleSecretChange("fanarttv_key", value)}
              disabled={savePending}
            />
          </ServiceSection>
          <ServiceSection
            title="Spotify (optional backup)"
            description="Fills in the albums and artist photos the free services miss, finds the albums Request Album cannot find on MusicBrainz, and powers Request Track. Leave both blank to skip Spotify."
          >
            <SecretInput
              id={spotifyClientIdId}
              name="spotify_client_id"
              label="Spotify client ID"
              value={form.spotify_client_id}
              onChange={value => handleSecretChange("spotify_client_id", value)}
              disabled={savePending}
            />
            <SecretInput
              id={spotifyClientSecretId}
              name="spotify_client_secret"
              label="Spotify client secret"
              value={form.spotify_client_secret}
              onChange={value =>
                handleSecretChange("spotify_client_secret", value)
              }
              disabled={savePending}
            />
          </ServiceSection>
        </CardContent>
      </Card>

      <SettingsSaveBar
        title="General settings"
        isDirty={isDirty}
        statusId={statusId}
        statusMessage={
          validationMessage ||
          "Saved settings are used by the backend on future requests."
        }
        statusTone={validationMessage ? "error" : "neutral"}
        onReset={resetForm}
        isPending={savePending}
        stickyClassName={
          isMiniPlayerVisible ? MINI_PLAYER_CLEARANCE_BOTTOM_CLASS : "bottom-4"
        }
        className={MOTION_SETTINGS_SURFACE_CLASS}
      />

      <ConfirmDialog
        open={confirmingImageRemoval}
        onOpenChange={setConfirmingImageRemoval}
        title="Delete downloaded images?"
        description="Turning off image downloads deletes the artwork saved in the static directory. Images load from their online sources again."
        confirmLabel="Delete images"
        pendingLabel="Deleting images..."
        pending={savePending}
        restoreFocusRef={imageRemovalReturnRef}
        fallbackFocusRef={downloadImagesSwitchRef}
        onConfirm={saveForm}
      />
    </SettingsPage>
  );
}

type ServiceSectionProps = {
  title: string;
  /** What the service adds, for one whose fields all share it. */
  description?: string;
  children: ReactNode;
};

function ServiceSection({ title, description, children }: ServiceSectionProps) {
  return (
    <section className="py-5 first:pt-0 last:pb-0">
      <h3 className="text-sm font-semibold text-foreground">{title}</h3>
      {description ? <FieldHint className="mt-1">{description}</FieldHint> : null}
      <div className="mt-3 grid gap-5 @2xl:grid-cols-2">{children}</div>
    </section>
  );
}

type SecretInputProps = {
  id: string;
  name: string;
  label: string;
  /** What leaving the field blank means; it clears the value by default. */
  hint?: string;
  value: string;
  onChange: (value: string) => void;
  disabled: boolean;
};

function SecretInput({
  id,
  name,
  label,
  hint = "Leave blank to clear this value.",
  value,
  onChange,
  disabled,
}: SecretInputProps) {
  const [visible, setVisible] = useState(false);
  const descriptionId = `${id}-description`;

  return (
    <div className="grid gap-2">
      <div>
        <Label htmlFor={id}>{label}</Label>
        <FieldHint id={descriptionId}>{hint}</FieldHint>
      </div>
      <div className="relative">
        <Input
          id={id}
          name={name}
          type={visible ? "text" : "password"}
          value={value}
          onChange={event => onChange(event.target.value)}
          // Busy (read-only) rather than disabled while the form saves:
          // Enter in this field is what submitted it, and a disabled field
          // would drop the focus it holds.
          busy={disabled}
          aria-describedby={descriptionId}
          autoComplete="off"
          variant="inset"
          size="lg"
          className="pr-11"
        />
        <Button
          type="button"
          variant="ghost-muted"
          size="icon-sm"
          onClick={() => setVisible(current => !current)}
          disabled={disabled}
          aria-label={visible ? `Hide ${label}` : `Show ${label}`}
          className="absolute top-1 right-1"
        >
          {visible ? (
            <EyeOff className="size-4" aria-hidden="true" />
          ) : (
            <Eye className="size-4" aria-hidden="true" />
          )}
        </Button>
      </div>
    </div>
  );
}

type TextInputProps = {
  id: string;
  name: string;
  label: string;
  /** What the field takes, read out with it. */
  hint: string;
  value: string;
  onChange: (value: string) => void;
  disabled: boolean;
  icon: ReactNode;
  inputMode?: "text" | "url";
  required?: boolean;
  invalid?: boolean;
  /** The Save bar's status line, which holds this field's error message. */
  statusId: string;
};

type PathInputProps = Omit<TextInputProps, "hint" | "inputMode">;

/** A directory the server writes to. */
function PathInput(props: PathInputProps) {
  return (
    <TextInput
      {...props}
      hint="The server must be able to write to this directory."
    />
  );
}

function TextInput({
  id,
  name,
  label,
  hint,
  value,
  onChange,
  disabled,
  icon,
  inputMode = "text",
  required = false,
  invalid = false,
  statusId,
}: TextInputProps) {
  const descriptionId = `${id}-description`;

  // content-start: beside a taller cell, such as a switch card, the stretched
  // rows would grow the icon's wrapper past the input and drop the icon
  // below it.
  return (
    <div className="grid content-start gap-2">
      <div>
        <Label htmlFor={id}>{label}</Label>
        <FieldHint id={descriptionId}>{hint}</FieldHint>
      </div>
      <div className="relative">
        <span className="absolute top-1/2 left-3 z-10 -translate-y-1/2 text-muted-foreground">
          {icon}
        </span>
        <Input
          id={id}
          name={name}
          type="text"
          inputMode={inputMode}
          spellCheck={inputMode === "url" ? false : undefined}
          autoComplete={inputMode === "url" ? "off" : undefined}
          value={value}
          onChange={event => onChange(event.target.value)}
          // Busy while the form saves, as in SecretInput.
          busy={disabled}
          required={required}
          aria-required={required || undefined}
          aria-invalid={invalid || undefined}
          aria-describedby={describedBy(descriptionId, invalid && statusId)}
          variant="inset"
          size="lg"
          className="pl-10"
        />
      </div>
    </div>
  );
}

/** Whether value is an absolute http or https address, as the server requires. */
// URL leaves search and hash empty for a bare "?" or "#", which the server
// refuses too: its path would land after them.
function isHttpAddress(value: string) {
  if (!URL.canParse(value) || /[?#]/.test(value)) return false;
  const url = new URL(value);
  return (url.protocol === "http:" || url.protocol === "https:") && url.host !== "" && url.search === "" && url.hash === "" && url.username === "" && url.password === "";
}

