/** @see https://developers.google.com/youtube/iframe_api_reference */

declare global {
  namespace YT {
    enum PlayerState {
      UNSTARTED = -1,
      ENDED = 0,
      PLAYING = 1,
      PAUSED = 2,
      BUFFERING = 3,
      CUED = 5,
    }

    enum PlayerError {
      INVALID_PARAM = 2,
      HTML5_ERROR = 5,
      NOT_FOUND = 100,
      NOT_ALLOWED = 101,
      NOT_ALLOWED_DISGUISE = 150,
    }

    interface PlayerOptions {
      height?: string | number;
      width?: string | number;
      videoId?: string;
      playerVars?: PlayerVars;
      events?: PlayerEvents;
    }

    interface PlayerVars {
      autoplay?: 0 | 1;
      cc_lang_pref?: string;
      cc_load_policy?: 0 | 1;
      color?: "red" | "white";
      controls?: 0 | 1;
      disablekb?: 0 | 1;
      enablejsapi?: 0 | 1;
      end?: number;
      fs?: 0 | 1;
      hl?: string;
      iv_load_policy?: 1 | 3;
      list?: string;
      listType?: "playlist" | "search" | "user_uploads";
      loop?: 0 | 1;
      modestbranding?: 0 | 1;
      origin?: string;
      playlist?: string;
      playsinline?: 0 | 1;
      rel?: 0 | 1;
      start?: number;
      widget_referrer?: string;
    }

    interface PlayerEvents {
      onReady?: (event: PlayerEvent) => void;
      onStateChange?: (event: OnStateChangeEvent) => void;
      onPlaybackQualityChange?: (event: OnPlaybackQualityChangeEvent) => void;
      onPlaybackRateChange?: (event: OnPlaybackRateChangeEvent) => void;
      onError?: (event: OnErrorEvent) => void;
      onAutoplayBlocked?: (event: PlayerEvent) => void;
      onApiChange?: (event: PlayerEvent) => void;
    }

    interface PlayerEvent {
      target: Player;
    }

    interface OnStateChangeEvent extends PlayerEvent {
      data: PlayerState;
    }

    interface OnPlaybackQualityChangeEvent extends PlayerEvent {
      data: string;
    }

    interface OnPlaybackRateChangeEvent extends PlayerEvent {
      data: number;
    }

    interface OnErrorEvent extends PlayerEvent {
      data: PlayerError;
    }

    class Player {
      constructor(elementId: string | HTMLElement, options: PlayerOptions);

      playVideo(): void;
      pauseVideo(): void;
      stopVideo(): void;
      seekTo(seconds: number, allowSeekAhead?: boolean): void;

      mute(): void;
      unMute(): void;
      isMuted(): boolean;
      setVolume(volume: number): void;
      getVolume(): number;

      setSize(width: number, height: number): void;

      getPlaybackRate(): number;
      setPlaybackRate(suggestedRate: number): void;
      getAvailablePlaybackRates(): number[];

      nextVideo(): void;
      previousVideo(): void;
      playVideoAt(index: number): void;

      getDuration(): number;
      getCurrentTime(): number;
      getVideoLoadedFraction(): number;
      getPlayerState(): PlayerState;
      getVideoUrl(): string;
      getVideoEmbedCode(): string;

      getPlaylist(): string[];
      getPlaylistIndex(): number;

      destroy(): void;
      getIframe(): HTMLIFrameElement;

      cueVideoById(videoId: string, startSeconds?: number): void;
      loadVideoById(videoId: string, startSeconds?: number): void;
      cueVideoByUrl(mediaContentUrl: string, startSeconds?: number): void;
      loadVideoByUrl(mediaContentUrl: string, startSeconds?: number): void;
    }
  }

  interface Window {
    YT: typeof YT;
    onYouTubeIframeAPIReady: () => void;
  }
}

export {};
