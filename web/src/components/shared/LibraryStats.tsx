import { useQuery, type QueryKey } from "@tanstack/react-query";
import type { LucideIcon } from "lucide-react";
import {
  type LibraryNoun,
  type LibraryQueryOptions,
} from "@/components/shared/LibraryAllTab";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import { nounForCount } from "@/lib/format";
import { apiErrorMessage, isApiFailure } from "@/lib/is-api-failure";
import { cn } from "@/lib/utils";

export type LibraryStatsFigure<TData> = {
  icon: LucideIcon;
  label: string;
  noun: LibraryNoun;
  getValue: (data: TData) => number;
};

type LibraryStatsProps<
  TData extends Record<string, unknown>,
  TKey extends QueryKey,
> = {
  queryOpts: LibraryQueryOptions<TData, TKey>;
  figures: LibraryStatsFigure<TData>[];
  className?: string;
};

// One labelled region, so a screen reader hears the figure once, not an
// icon, a number and a word per figure.
export default function LibraryStats<
  TData extends Record<string, unknown>,
  TKey extends QueryKey,
>({ queryOpts, figures, className }: LibraryStatsProps<TData, TKey>) {
  const { data, isError, isLoading, refetch } = useQuery(queryOpts);

  if (isError || isApiFailure(data)) {
    return (
      <div className={className}>
        <LoadErrorAlert
          message={apiErrorMessage(data, "Couldn’t load library statistics.")}
          onRetry={() => void refetch()}
        />
      </div>
    );
  }

  const payload = data?.error === false ? data.data : null;
  const counts = figures.map(figure =>
    payload ? figure.getValue(payload) : 0,
  );
  const regionLabel = isLoading
    ? "Library statistics: loading"
    : `Library statistics: ${figures
        .map((figure, i) => `${counts[i]} ${nounForCount(counts[i], figure.noun)}`)
        .join(", ")}`;

  return (
    <section
      className={cn("flex flex-wrap gap-x-6 gap-y-3", className)}
      aria-label={regionLabel}
    >
      {figures.map(({ icon: Icon, label }, i) => (
        <div key={label} className="flex items-center gap-2">
          <Icon className="size-4 text-primary" aria-hidden="true" />
          <span className="font-medium text-foreground">
            {isLoading ? "—" : counts[i]}
          </span>
          <span className="text-muted-foreground">{label}</span>
        </div>
      ))}
    </section>
  );
}
