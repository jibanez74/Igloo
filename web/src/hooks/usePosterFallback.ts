import { useState, type SyntheticEvent } from "react";

export function usePosterFallback(posterUrl: string) {
  const [failedPosterUrl, setFailedPosterUrl] = useState<string | null>(null);
  const showPoster = posterUrl !== "" && failedPosterUrl !== posterUrl;
  const onError = ({ currentTarget: image }: SyntheticEvent<HTMLImageElement>) => {
    // The smaller copy may be the one that failed; the browser never tries
    // the full one by itself. Without a srcset it loads src.
    if (image.srcset) image.removeAttribute("srcset");
    else setFailedPosterUrl(posterUrl);
  };
  return { showPoster, onError };
}
