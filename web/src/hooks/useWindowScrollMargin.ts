import { useEffect, useRef, useState } from "react";

/**
 * The app shell scrolls the window, so the list's document top is the margin.
 */
export function useWindowScrollMargin<T extends HTMLElement = HTMLDivElement>() {
  const listRef = useRef<T>(null);
  const [scrollMargin, setScrollMargin] = useState(0);

  useEffect(() => {
    const listElement = listRef.current;
    if (!listElement) {
      return;
    }

    const updateScrollMargin = () => {
      setScrollMargin(listElement.getBoundingClientRect().top + window.scrollY);
    };

    updateScrollMargin();

    const resizeObserver =
      typeof ResizeObserver === "undefined"
        ? null
        : new ResizeObserver(updateScrollMargin);

    resizeObserver?.observe(listElement);
    if (typeof document !== "undefined") {
      resizeObserver?.observe(document.body);
    }
    window.addEventListener("resize", updateScrollMargin);

    return () => {
      resizeObserver?.disconnect();
      window.removeEventListener("resize", updateScrollMargin);
    };
  }, []);

  return { listRef, scrollMargin };
}
