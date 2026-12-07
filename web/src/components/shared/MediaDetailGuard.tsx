import type { ReactNode } from "react";
import MediaNotFound, {
  type BackDestination,
} from "@/components/shared/MediaNotFound";
import { capitalize } from "@/lib/format";

type MediaDetailGuardProps<TPayload> = {
  id: number | null;
  noun: string;
  back: BackDestination;
  isPending: boolean;
  isError: boolean;
  data: { error: boolean; message?: string; status?: number } | undefined;
  payload: TPayload | null;
  skeleton: ReactNode;
  onRetry?: () => void;
  /** Past the guard the id is known to be a number. */
  children: (payload: TPayload, id: number) => ReactNode;
};

/**
 * The UI owns every sentence: neither the client's canned "404 - …" nor a
 * lowercase server constant ever reaches the reader. Children take the
 * payload as an argument so it stays narrowed.
 */
export default function MediaDetailGuard<TPayload>({
  id,
  noun,
  back,
  isPending,
  isError,
  data,
  payload,
  skeleton,
  onRetry,
  children,
}: MediaDetailGuardProps<TPayload>) {
  const notFoundHeading = `${capitalize(noun)} not found`;

  if (id == null) {
    return (
      <MediaNotFound
        heading={notFoundHeading}
        message={`That ${noun} link is not valid.`}
        back={back}
      />
    );
  }

  if (data?.error && data.status === 404) {
    return (
      <MediaNotFound
        heading={notFoundHeading}
        message={`We couldn't find that ${noun}.`}
        back={back}
      />
    );
  }

  if (data?.error && data.status === 403) {
    return (
      <MediaNotFound
        heading="No access"
        message={`You don't have access to this ${noun}.`}
        back={back}
      />
    );
  }

  if (isError || data?.error) {
    return (
      <MediaNotFound
        heading={`Couldn’t load this ${noun}`}
        message={`Something went wrong while loading this ${noun}.`}
        back={back}
        onRetry={onRetry}
      />
    );
  }

  if (isPending) {
    return <>{skeleton}</>;
  }

  if (payload == null) {
    return (
      <MediaNotFound
        heading={notFoundHeading}
        message={`We couldn't find that ${noun}.`}
        back={back}
      />
    );
  }

  return <>{children(payload, id)}</>;
}
