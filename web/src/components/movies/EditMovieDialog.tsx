import { useEffect, useReducer, useState, type Dispatch, type RefObject } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import {
  identifyMovie,
  updateMovieMetadata,
} from "@/lib/api";
import {
  DIALOG_SCROLL_BODY_CLASS,
  DIALOG_SCROLL_CONTENT_CLASS,
  DIALOG_SCROLL_HEADER_CLASS,
} from "@/lib/constants";
import { invalidateLibraryQueries } from "@/lib/library-cache";
import { libraryMovieDetailsQueryOpts } from "@/lib/query-opts";
import { unwrapInt, unwrapString } from "@/lib/nullable";
import {
  showActionFailed,
  showInfo,
  showSuccess,
  showUpdated,
} from "@/lib/toast-helpers";
import { Spinner } from "@/components/ui/spinner";
import { Button } from "@/components/ui/button";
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
import { sessionEndedSince, sessionStamp } from "@/lib/session";
import type {
  LibraryMovieDetailsMovieType,
  UpdateMovieMetadataRequest,
} from "@/types/movies";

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

type MovieMetadataFormState = {
  baseline: MovieMetadataForm;
  draft: MovieMetadataForm;
};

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

function buildMovieMetadataForm(
  movie: LibraryMovieDetailsMovieType,
): MovieMetadataForm {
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

function createMovieMetadataFormState(
  movie: LibraryMovieDetailsMovieType,
): MovieMetadataFormState {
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
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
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
            <TabsTrigger value="tmdb" className="flex-1">
              Identify with TMDB
            </TabsTrigger>
            <TabsTrigger value="manual" className="flex-1">
              Manual
            </TabsTrigger>
          </TabsList>

          <TabsContent key={`tmdb-${movieId}`} value="tmdb">
            <TmdbTab movieId={movieId} movie={movie} onOpenChange={onOpenChange} />
          </TabsContent>

          <TabsContent key={`manual-${movieId}`} value="manual">
            <ManualTab movieId={movieId} movie={movie} onOpenChange={onOpenChange} />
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
  await router.invalidate({
    filter: match => match.routeId === "/_auth/movies/$id/",
  });
}

function TmdbTab({
  movieId,
  movie,
  onOpenChange,
}: {
  movieId: number;
  movie: LibraryMovieDetailsMovieType;
  onOpenChange: (open: boolean) => void;
}) {
  const queryClient = useQueryClient();
  const router = useRouter();

  async function handleApply(selectedId: number) {
    const session = sessionStamp();
    const res = await identifyMovie(movieId, selectedId);
    // The next reader's cache and page are not ours.
    if (sessionEndedSince(session)) return;
    if (res.error) {
      showActionFailed("identify movie", res);
      return;
    }

    showSuccess("Movie identified successfully");
    onOpenChange(false);
    await refreshMovieDetails(queryClient, router, movieId);
  }

  return (
    <TmdbMoviePicker
      confirmLabel="Apply Selected"
      initialTitle={movie.title}
      initialYear={String(unwrapInt(movie.year) ?? "")}
      initialTmdbId={String(unwrapInt(movie.tmdb_id) ?? "")}
      onConfirm={async selectedResult => handleApply(selectedResult.tmdb_id)}
      showTmdbIdInput
    />
  );
}

function ManualTab({
  movieId,
  movie,
  onOpenChange,
}: {
  movieId: number;
  movie: LibraryMovieDetailsMovieType;
  onOpenChange: (open: boolean) => void;
}) {
  const queryClient = useQueryClient();
  const router = useRouter();
  const [saving, setSaving] = useState(false);
  const [form, dispatchForm] = useReducer(
    movieMetadataFormReducer,
    movie,
    createMovieMetadataFormState,
  );

  useEffect(() => {
    dispatchForm({
      type: "source",
      baseline: buildMovieMetadataForm(movie),
    });
  }, [movie]);

  const { draft, baseline } = form;
  async function handleSave() {
    setSaving(true);

    const body = buildUpdateMovieMetadataRequest(draft, baseline);

    if (Object.keys(body).length === 0) {
      showInfo("No changes to save");
      setSaving(false);
      return;
    }

    const session = sessionStamp();
    const res = await updateMovieMetadata(movieId, body);
    // The next reader's cache and page are not ours.
    if (sessionEndedSince(session)) return;
    // updateMovieMetadata resolves an envelope and never rejects, so this clears on
    // both outcomes; `finally` would bail the React Compiler out of the component.
    // react-doctor-disable-next-line react-doctor/no-loading-flag-reset-outside-finally
    setSaving(false);

    if (res.error) {
      showActionFailed("update movie", res);
      return;
    }

    showUpdated("Movie");
    onOpenChange(false);
    await refreshMovieDetails(queryClient, router, movieId);
  }

  return (
    <div className="space-y-4">
      <div className="grid gap-3 sm:grid-cols-2">
        {MANUAL_FIELDS.map(spec => (
          <ManualField key={spec.id} spec={spec} value={draft[spec.field]} dispatch={dispatchForm} />
        ))}
      </div>

      <FieldGroup
        label="Overview"
        htmlFor="manual-overview"
        labelId={MANUAL_OVERVIEW_LABEL_ID}
      >
        <Textarea
          id="manual-overview"
          aria-labelledby={MANUAL_OVERVIEW_LABEL_ID}
          value={draft.overview}
          onChange={(e) =>
            dispatchForm({
              type: "field",
              field: "overview",
              value: e.target.value,
            })
          }
          rows={4}
        />
      </FieldGroup>

      <Button
        onClick={handleSave}
        disabled={saving}
        variant="accent"
        className="w-full"
      >
        {saving && <Spinner />}
        {saving ? "Saving…" : "Save Changes"}
      </Button>
    </div>
  );
}

type ManualFieldProps = {
  spec: (typeof MANUAL_FIELDS)[number];
  value: string;
  dispatch: Dispatch<MovieMetadataFormAction>;
};

// Its own component, so typing in one field leaves the others' inputs alone:
// React writes a re-rendered input's value again, and the date input warns
// about a timestamp every time.
function ManualField({ spec, value, dispatch }: ManualFieldProps) {
  const { field, label, id, type, placeholder } = spec;

  return (
    <FieldGroup label={label} htmlFor={id}>
      <Input
        id={id}
        type={type}
        value={value}
        onChange={e => dispatch({ type: "field", field, value: e.target.value })}
        placeholder={placeholder}
      />
    </FieldGroup>
  );
}

function FieldGroup({
  label,
  htmlFor,
  labelId,
  children,
}: {
  label: string;
  htmlFor: string;
  labelId?: string;
  children: React.ReactNode;
}) {
  return (
    <div>
      <Label id={labelId} htmlFor={htmlFor} tone="muted">
        {label}
      </Label>
      <div className="mt-1">{children}</div>
    </div>
  );
}
