import { useEffect, useReducer, type Dispatch, type RefObject } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { identifyMovie, updateMovieMetadata } from "@/lib/api";
import {
  DIALOG_SCROLL_BODY_CLASS,
  DIALOG_SCROLL_CONTENT_CLASS,
  DIALOG_SCROLL_HEADER_CLASS,
} from "@/lib/constants";
import { invalidateLibraryQueries } from "@/lib/library-cache";
import { libraryMovieDetailsQueryOpts } from "@/lib/query-opts";
import { unwrapInt, unwrapString } from "@/lib/nullable";
import { showActionFailed, showInfo, showSuccess, showUpdated } from "@/lib/toast-helpers";
import BusyButton from "@/components/shared/BusyButton";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Label } from "@/components/ui/label";
import TmdbMoviePicker from "@/components/movies/TmdbMoviePicker";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { restoreFocusOnClose } from "@/hooks/useDialogFocusRestore";
import { useOpeningStamp } from "@/hooks/useOpeningStamp";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import type { LibraryMovieDetailsMovieType, UpdateMovieMetadataRequest } from "@/types/movies";

type Props = {
  movieId: number;
  movie: LibraryMovieDetailsMovieType;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

const MANUAL_OVERVIEW_LABEL_ID = "manual-overview-label";

const movieMetadataFields = [
  "title",
  "year",
  "releaseDate",
  "overview",
  "tagLine",
  "certification",
  "posterPath",
  "backdropPath",
  "language",
] as const;

type MovieMetadataField = (typeof movieMetadataFields)[number];

type MovieMetadataForm = Record<MovieMetadataField, string>;

type MovieMetadataFormState = { baseline: MovieMetadataForm; draft: MovieMetadataForm };

type MovieMetadataFormAction =
  | { type: "field"; field: MovieMetadataField; value: string }
  | { type: "source"; baseline: MovieMetadataForm };

const MANUAL_FIELDS: {
  field: MovieMetadataField;
  label: string;
  id: string;
  type?: string;
  placeholder?: string;
}[] = [
  { field: "title", label: "Title", id: "manual-title" },
  { field: "year", label: "Year", id: "manual-year", type: "number" },
  { field: "releaseDate", label: "Release Date", id: "manual-release-date", type: "date" },
  { field: "certification", label: "Certification", id: "manual-certification", placeholder: "e.g. PG-13, R" },
  { field: "language", label: "Language", id: "manual-language", placeholder: "e.g. en" },
  { field: "tagLine", label: "Tagline", id: "manual-tagline" },
  { field: "posterPath", label: "Poster Path", id: "manual-poster", placeholder: "/abcdef.jpg" },
  { field: "backdropPath", label: "Backdrop Path", id: "manual-backdrop", placeholder: "/abcdef.jpg" },
];

function buildMovieMetadataForm(movie: LibraryMovieDetailsMovieType): MovieMetadataForm {
  return {
    title: movie.title,
    year: String(unwrapInt(movie.year) ?? ""),
    releaseDate: unwrapString(movie.release_date) ?? "",
    overview: unwrapString(movie.overview) ?? "",
    tagLine: unwrapString(movie.tag_line) ?? "",
    certification: unwrapString(movie.certification) ?? "",
    posterPath: unwrapString(movie.poster_path) ?? "",
    backdropPath: unwrapString(movie.backdrop_path) ?? "",
    language: unwrapString(movie.language) ?? "",
  };
}

function createMovieMetadataFormState(movie: LibraryMovieDetailsMovieType): MovieMetadataFormState {
  const baseline = buildMovieMetadataForm(movie);
  return { baseline, draft: { ...baseline } };
}

function movieMetadataFormReducer(
  state: MovieMetadataFormState,
  action: MovieMetadataFormAction,
): MovieMetadataFormState {
  if (action.type === "field") {
    return { ...state, draft: { ...state.draft, [action.field]: action.value } };
  }

  if (movieMetadataFields.every(field => state.baseline[field] === action.baseline[field])) {
    return state;
  }

  // An edited field keeps its edit; the rest follow the refetched movie.
  const draft = { ...action.baseline };
  for (const field of movieMetadataFields) {
    if (state.draft[field] !== state.baseline[field]) draft[field] = state.draft[field];
  }
  return { baseline: action.baseline, draft };
}

function buildUpdateMovieMetadataRequest(
  draft: MovieMetadataForm,
  baseline: MovieMetadataForm,
): UpdateMovieMetadataRequest {
  const body: UpdateMovieMetadataRequest = {};

  if (draft.title !== baseline.title) body.title = draft.title;

  const year = parseInt(draft.year, 10);
  const baselineYear = parseInt(baseline.year, 10);
  if (year > 0 && year !== baselineYear) body.year = year;
  else if (!draft.year.trim() && baseline.year.trim()) body.year = 0;

  if (draft.releaseDate !== baseline.releaseDate) {
    body.release_date = draft.releaseDate;
  }
  if (draft.overview !== baseline.overview) body.overview = draft.overview;
  if (draft.tagLine !== baseline.tagLine) body.tag_line = draft.tagLine;
  if (draft.certification !== baseline.certification) {
    body.certification = draft.certification;
  }
  if (draft.posterPath !== baseline.posterPath) {
    body.poster_path = draft.posterPath;
  }
  if (draft.backdropPath !== baseline.backdropPath) {
    body.backdrop_path = draft.backdropPath;
  }
  if (draft.language !== baseline.language) body.language = draft.language;
  return body;
}

export default function EditMovieDialog({
  movieId,
  movie,
  open,
  onOpenChange,
  restoreFocusRef,
}: Props) {
  const queryClient = useQueryClient();
  const router = useRouter();
  // The page can move to another movie under a running save.
  const stampOpening = useOpeningStamp(open && movieId);

  const identifyMutation = useSessionMutation({
    networkMode: "always",
    mutationFn: ({ id, tmdbId }: { id: number; tmdbId: number }) => identifyMovie(id, tmdbId),
    onSuccess: (res, { id }) => {
      if (res.error) {
        showActionFailed("identify movie", res);
        return;
      }
      showSuccess("Movie identified successfully");
      void refreshMovieDetails(queryClient, router, id);
    },
    onError: () => showActionFailed("identify movie"),
  });

  const updateMutation = useSessionMutation({
    networkMode: "always",
    mutationFn: ({ id, body }: { id: number; body: UpdateMovieMetadataRequest }) =>
      updateMovieMetadata(id, body),
    onSuccess: (res, { id }) => {
      if (res.error) {
        showActionFailed("update movie", res);
        return;
      }
      showUpdated("Movie");
      void refreshMovieDetails(queryClient, router, id);
    },
    onError: () => showActionFailed("update movie"),
  });

  const busy = identifyMutation.isPending || updateMutation.isPending;

  const closeWhenDone = () => {
    const isSameOpening = stampOpening();
    return {
      onSuccess: (res: { error: boolean }) => {
        if (!res.error && isSameOpening()) onOpenChange(false);
      },
    };
  };
  return (
    <Dialog open={open} busy={busy} onOpenChange={onOpenChange}>
      <DialogContent
        size="2xl"
        className={DIALOG_SCROLL_CONTENT_CLASS}
        onCloseAutoFocus={restoreFocusOnClose(restoreFocusRef)}
      >
        <DialogHeader className={DIALOG_SCROLL_HEADER_CLASS}>
          <DialogTitle>Edit Movie</DialogTitle>
          <DialogDescription>
            Identify with TMDB to replace all metadata, or manually edit
            individual fields.
          </DialogDescription>
        </DialogHeader>
        <div className={DIALOG_SCROLL_BODY_CLASS}>
        <Tabs defaultValue="tmdb">
          <TabsList className="w-full">
            <TabsTrigger value="tmdb" className="flex-1" disabled={busy}>Identify with TMDB</TabsTrigger>
            <TabsTrigger value="manual" className="flex-1" disabled={busy}>Manual</TabsTrigger>
          </TabsList>
          <TabsContent key={`tmdb-${movieId}`} value="tmdb">
            <TmdbMoviePicker
              confirmLabel="Apply Selected"
              confirmingLabel="Applying…"
              confirming={identifyMutation.isPending}
              initialTitle={movie.title}
              initialYear={String(unwrapInt(movie.year) ?? "")}
              initialTmdbId={String(unwrapInt(movie.tmdb_id) ?? "")}
              onConfirm={result =>
                identifyMutation.mutate({ id: movieId, tmdbId: result.tmdb_id }, closeWhenDone())
              }
              showTmdbIdInput
            />
          </TabsContent>
          <TabsContent key={`manual-${movieId}`} value="manual">
            <ManualTab
              movie={movie}
              saving={updateMutation.isPending}
              onSave={body => updateMutation.mutate({ id: movieId, body }, closeWhenDone())}
            />
          </TabsContent>
        </Tabs>
        </div>
      </DialogContent>
    </Dialog>
  );
}

// The page's head takes the title from loader data, so wait for the details
// refetch, then reload that route.
async function refreshMovieDetails(
  queryClient: QueryClient,
  router: ReturnType<typeof useRouter>,
  movieId: number,
) {
  invalidateLibraryQueries(queryClient, "movies");
  // Join the refetch the line above started rather than restart it.
  await queryClient.invalidateQueries(
    { queryKey: libraryMovieDetailsQueryOpts(movieId).queryKey },
    { cancelRefetch: false },
  );
  await router.invalidate({ filter: match => match.routeId === "/_auth/_session/movies/$id/" });
}

type ManualTabProps = {
  movie: LibraryMovieDetailsMovieType;
  saving: boolean;
  onSave: (body: UpdateMovieMetadataRequest) => void;
};

function ManualTab({ movie, saving, onSave }: ManualTabProps) {
  const [form, dispatchForm] = useReducer(
    movieMetadataFormReducer,
    movie,
    createMovieMetadataFormState,
  );

  useEffect(() => {
    dispatchForm({ type: "source", baseline: buildMovieMetadataForm(movie) });
  }, [movie]);

  const { draft, baseline } = form;
  function handleSave() {
    const body = buildUpdateMovieMetadataRequest(draft, baseline);
    if (Object.keys(body).length === 0) {
      showInfo("No changes to save");
      return;
    }
    onSave(body);
  }
  return (
    <div className="space-y-4">
      <div className="grid gap-3 sm:grid-cols-2">
        {MANUAL_FIELDS.map(spec => (
          <ManualField
            key={spec.id}
            spec={spec}
            value={draft[spec.field]}
            busy={saving}
            dispatch={dispatchForm}
          />
        ))}
      </div>
      <FieldGroup label="Overview" htmlFor="manual-overview" labelId={MANUAL_OVERVIEW_LABEL_ID}>
        <Textarea
          id="manual-overview"
          aria-labelledby={MANUAL_OVERVIEW_LABEL_ID}
          value={draft.overview}
          busy={saving}
          onChange={(e) => dispatchForm({ type: "field", field: "overview", value: e.target.value })
          }
          rows={4}
        />
      </FieldGroup>
      <BusyButton
        onClick={handleSave}
        busy={saving}
        busyLabel="Saving…"
        variant="accent"
        className="w-full"
      >
        Save Changes
      </BusyButton>
    </div>
  );
}

type ManualFieldProps = {
  spec: (typeof MANUAL_FIELDS)[number];
  value: string;
  busy: boolean;
  dispatch: Dispatch<MovieMetadataFormAction>;
};

// Its own component, so typing in one field leaves the others' inputs alone:
// React writes a re-rendered input's value again, and the date input warns
// about a timestamp every time.
function ManualField({ spec, value, busy, dispatch }: ManualFieldProps) {
  const { field, label, id, type, placeholder } = spec;
  return (
    <FieldGroup label={label} htmlFor={id}>
      <Input
        id={id}
        type={type}
        value={value}
        busy={busy}
        onChange={e => dispatch({ type: "field", field, value: e.target.value })}
        placeholder={placeholder}
      />
    </FieldGroup>
  );
}

function FieldGroup({ label, htmlFor, labelId, children }: {
  label: string;
  htmlFor: string;
  labelId?: string;
  children: React.ReactNode;
}) {
  return (
    <div>
      <Label id={labelId} htmlFor={htmlFor} tone="muted">{label}</Label>
      <div className="mt-1">{children}</div>
    </div>
  );
}
