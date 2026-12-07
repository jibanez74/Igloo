import { Badge } from "@/components/ui/badge";

export default function MusicGenreList({ genres }: { genres: string[] }) {
  if (genres.length === 0) return null;

  return (
    <ul
      className="mt-4 flex list-none flex-wrap justify-center gap-2 lg:justify-start"
      aria-label={`Genres: ${genres.join(", ")}`}
    >
      {genres.map(genre => (
        <li key={genre}>
          <Badge variant="tinted" size="lg" className="font-normal">
            {genre}
          </Badge>
        </li>
      ))}
    </ul>
  );
}
