import { FOCUS_VISIBLE_RING_CLASS } from "@/lib/constants";
import { cn } from "@/lib/utils";

type DetailTitleHeadingProps = {
  id: string;
  title: string;
  year: number | null;
  dateTime: string | null;
};

export default function DetailTitleHeading({
  id,
  title,
  year,
  dateTime,
}: DetailTitleHeadingProps) {
  return (
    <h1
      id={id}
      tabIndex={-1}
      className={cn(
        "flex w-full max-w-full min-w-0 flex-col gap-1 rounded-sm text-2xl font-bold wrap-break-word text-white drop-shadow-lg sm:gap-0 sm:text-3xl lg:flex-row lg:flex-wrap lg:items-baseline lg:gap-x-3 lg:text-4xl xl:text-5xl",
        FOCUS_VISIBLE_RING_CLASS,
      )}
    >
      <span className="min-w-0">{title}</span>
      {/* Keeps "Gladiator (2000)" from reading as one word. */}
      {year != null && " "}
      {year != null && (
        <span className="shrink-0 font-normal text-white/80 sm:text-3xl lg:text-4xl xl:text-5xl">
          (<time dateTime={dateTime ?? undefined}>{year}</time>)
        </span>
      )}
    </h1>
  );
}
