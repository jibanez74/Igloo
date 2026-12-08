import { useEffect, useRef, useState } from "react";
import type { RefObject } from "react";
import { showInfo } from "@/lib/toast-helpers";
import {
  canRequestElementFullscreen,
  exitDocumentFullscreen,
  getFullscreenElement,
  isDocumentFullscreenEntryLikely,
  isWebKitVideoFullscreen,
  requestElementFullscreen,
  tryWebKitVideoEnterFullscreen,
  tryWebKitVideoExitFullscreen,
} from "@/lib/fullscreen";

type VideoFullscreenOptions = {
  containerRef: RefObject<HTMLElement | null>;
  videoRef: RefObject<HTMLVideoElement | null>;
};

type FullscreenMode = "none" | "document" | "webkitVideo" | "immersiveViewport";

type ToggleFullscreenOptions = {
  /** Off for the pre-roll: its element is the movie warming up underneath. */
  videoFallback?: boolean;
};

export function useVideoFullscreen({
  containerRef,
  videoRef,
}: VideoFullscreenOptions) {
  const [fullscreenMode, setFullscreenModeState] =
    useState<FullscreenMode>("none");
  const fullscreenModeRef = useRef<FullscreenMode>("none");
  const setFullscreenMode = (mode: FullscreenMode) => {
    fullscreenModeRef.current = mode;
    setFullscreenModeState(mode);
  };

  const isFullscreen =
    fullscreenMode === "document" || fullscreenMode === "webkitVideo";
  const isImmersiveViewport = fullscreenMode === "immersiveViewport";
  const chromeFullscreenMode = fullscreenMode !== "none";

  useEffect(() => {
    const onFullscreenChange = () => {
      const entering = !!getFullscreenElement();
      if (entering) {
        setFullscreenMode("document");
      } else {
        if (fullscreenModeRef.current === "document") {
          setFullscreenMode("none");
        }
      }
    };
    document.addEventListener("fullscreenchange", onFullscreenChange);
    document.addEventListener("webkitfullscreenchange", onFullscreenChange);
    return () => {
      document.removeEventListener("fullscreenchange", onFullscreenChange);
      document.removeEventListener(
        "webkitfullscreenchange",
        onFullscreenChange,
      );
    };
  }, []);

  // WebKit video-only fullscreen events fire on the <video>, which mounts late
  // and is replaced on a source swap; document capture reaches the current one.
  useEffect(() => {
    const isOurVideo = (event: Event) =>
      videoRef.current !== null && event.target === videoRef.current;

    const onWebKitBegin = (event: Event) => {
      if (!isOurVideo(event)) return;
      setFullscreenMode("webkitVideo");
    };
    const onWebKitEnd = (event: Event) => {
      if (!isOurVideo(event)) return;
      setFullscreenMode("none");
    };

    document.addEventListener("webkitbeginfullscreen", onWebKitBegin, true);
    document.addEventListener("webkitendfullscreen", onWebKitEnd, true);
    return () => {
      document.removeEventListener("webkitbeginfullscreen", onWebKitBegin, true);
      document.removeEventListener("webkitendfullscreen", onWebKitEnd, true);
    };
  }, [videoRef]);

  useEffect(() => {
    if (!isImmersiveViewport) return;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      document.body.style.overflow = previousOverflow;
    };
  }, [isImmersiveViewport]);

  // A video torn down in WebKit video-only fullscreen fires its end event on a
  // detached node, so its leaving the document clears the mode.
  useEffect(() => {
    if (fullscreenMode !== "webkitVideo") return;
    const video = videoRef.current;
    if (!video?.isConnected) {
      setFullscreenMode("none");
      return;
    }
    const observer = new MutationObserver(() => {
      if (video.isConnected || fullscreenModeRef.current !== "webkitVideo") {
        return;
      }
      setFullscreenMode("none");
    });
    observer.observe(document.body, { childList: true, subtree: true });
    return () => observer.disconnect();
  }, [fullscreenMode, videoRef]);

  const dropStaleWebKitVideoMode = (): boolean => {
    if (fullscreenModeRef.current !== "webkitVideo") return false;
    const video = videoRef.current;
    if (video && isWebKitVideoFullscreen(video)) return false;
    setFullscreenMode("none");
    return true;
  };

  // The container goes fullscreen; the video is absent during the pre-roll.
  const toggleFullscreen = async ({
    videoFallback = true,
  }: ToggleFullscreenOptions = {}) => {
    const container = containerRef.current;
    const video = videoRef.current;
    if (!container) return;

    if (dropStaleWebKitVideoMode()) return;
    if (getFullscreenElement()) {
      void exitDocumentFullscreen();
      return;
    }
    if (fullscreenModeRef.current === "webkitVideo") {
      if (video) tryWebKitVideoExitFullscreen(video);
      return;
    }
    if (fullscreenModeRef.current === "immersiveViewport") {
      setFullscreenMode("none");
      return;
    }

    const enterFallback = () => {
      if (videoFallback && video && tryWebKitVideoEnterFullscreen(video)) {
        return;
      }
      setFullscreenMode("immersiveViewport");
      showInfo(
        "Full screen isn't available in this browser. Using expanded view instead.",
      );
    };

    if (
      !canRequestElementFullscreen(container) ||
      !isDocumentFullscreenEntryLikely()
    ) {
      enterFallback();
      return;
    }

    try {
      await requestElementFullscreen(container);
    } catch {
      enterFallback();
    }
  };

  const exitFullscreenIfActive = (): boolean => {
    if (dropStaleWebKitVideoMode()) return true;
    if (getFullscreenElement()) {
      void exitDocumentFullscreen();
      return true;
    }
    const video = videoRef.current;
    if (
      fullscreenModeRef.current === "webkitVideo" &&
      video &&
      tryWebKitVideoExitFullscreen(video)
    ) {
      return true;
    }
    if (fullscreenModeRef.current === "immersiveViewport") {
      setFullscreenMode("none");
      return true;
    }
    return false;
  };

  return {
    isFullscreen,
    isImmersiveViewport,
    chromeFullscreenMode,
    toggleFullscreen,
    exitFullscreenIfActive,
  };
}
