import { describe, expect, it } from "vitest";
import {
  ALBUMS_PAGINATED_KEY,
  ALBUMS_PER_PAGE,
  AUDIO_VOLUME_STEP,
  DIALOG_SCROLL_BODY_CLASS,
  DIALOG_SCROLL_CONTENT_CLASS,
  DIALOG_SCROLL_HEADER_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  HOME_RAIL_ALBUM_ITEM_CLASS,
  HOME_RAIL_POSTER_ITEM_CLASS,
  LIKED_TRACKS_KEY,
  LIKED_TRACKS_PER_PAGE,
  MEDIA_FALLBACK_SURFACE_CLASS,
  MOVIES_BY_GENRE_KEY,
  MOVIES_LIBRARY_KEY,
  MOVIES_LIKED_KEY,
  MOVIE_VOLUME_STEP,
  MOVIES_PER_PAGE,
  MOTION_PLAYER_CHROME_BUTTON_CLASS,
  MUSICIANS_PAGINATED_KEY,
  MUSICIANS_PER_PAGE,
  NOTIFICATION_TITLES,
  PLAYER_ICON_BUTTON_CLASS,
  PLAYER_PRIMARY_BUTTON_CLASS,
  PLAYER_TRANSPORT_INERT_CLASS,
  PLAYLIST_TRACKS_KEY,
  SCROLL_RAIL_ARROW_CLASS,
  SCROLL_RAIL_BLEED_CLASS,
  SCROLL_RAIL_EDGE_CLASS,
  SCROLL_RAIL_SCROLLER_CLASS,
  PLAYLIST_TRACKS_PAGE_SIZE,
  SEARCH_CATEGORY_KEYS,
  SEARCH_PER_PAGE,
  SHOWS_BY_GENRE_KEY,
  SHOWS_LIBRARY_KEY,
  SHOWS_PER_PAGE,
  STREAM_MODE_IDS,
  STREAM_MODES,
  TRACKS_INFINITE_KEY,
  TRACKS_INFINITE_PAGE_SIZE,
  WATCH_ROOM_CLIENT_EVENT_TYPES,
  WATCH_ROOM_EVENT_TYPES,
} from "@/lib/constants";
import { ELEVATION_TOKENS, SHADOW_SCALE } from "@/lib/theme-tokens";
import {
  albumsPaginatedQueryOpts,
  likedMoviesQueryOpts,
  likedTracksQueryOpts,
  moviesByGenreQueryOpts,
  moviesLibraryQueryOpts,
  musiciansPaginatedQueryOpts,
  playlistTracksInfiniteQueryOpts,
  searchCategoryQueryOpts,
  showsByGenreQueryOpts,
  showsLibraryQueryOpts,
  tracksInfiniteQueryOpts,
} from "@/lib/query-opts";

describe("constants contracts", () => {
  it("keeps the single shadcn focus-ring recipe (design-system §1.7)", () => {
    expect(FOCUS_VISIBLE_RING_CLASS).toBe(
      "focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-hidden",
    );
  });

  it("keeps player chrome buttons on the single ring recipe and shared motion (design-system §1.7, §3.5)", () => {
    for (const constant of [
      PLAYER_ICON_BUTTON_CLASS,
      PLAYER_PRIMARY_BUTTON_CLASS,
    ]) {
      expect(constant).toContain(FOCUS_VISIBLE_RING_CLASS);
      expect(constant).toContain(MOTION_PLAYER_CHROME_BUTTON_CLASS);
      // No plain `focus:` variants — rings are keyboard-only (focus-visible).
      expect(constant).not.toMatch(/(^|[^-])focus:/);
      // Forced colors take the fill away, and the icon alone is no button.
      expect(constant.split(" ")).toContain("forced-colors:border");
    }
    // Loading/inert transport controls stay focusable: aria-disabled, never disabled.
    expect(PLAYER_PRIMARY_BUTTON_CLASS).toContain("aria-disabled:opacity-50");
    expect(PLAYER_PRIMARY_BUTTON_CLASS).not.toMatch(/(^|\s)disabled:/);
    expect(PLAYER_TRANSPORT_INERT_CLASS).toBe(
      "aria-disabled:cursor-not-allowed aria-disabled:opacity-30",
    );
    expect(AUDIO_VOLUME_STEP).toBe(0.1);
    expect(AUDIO_VOLUME_STEP).toBe(MOVIE_VOLUME_STEP);
  });

  it("keeps rails on the shell bleed with hover/focus-parity arrows (design-system §3.2)", () => {
    expect(SCROLL_RAIL_BLEED_CLASS).toContain("-mx-4 sm:-mx-6 lg:-mx-8");
    expect(SCROLL_RAIL_BLEED_CLASS).toContain("group/rail");
    expect(SCROLL_RAIL_SCROLLER_CLASS).toContain("overflow-x-auto");
    for (const cls of ["px-4", "sm:px-6", "lg:px-8"]) {
      expect(SCROLL_RAIL_SCROLLER_CLASS.split(" ")).toContain(cls);
    }
    expect(SCROLL_RAIL_EDGE_CLASS).toContain("pointer-events-none");
    expect(SCROLL_RAIL_ARROW_CLASS).toContain("group-hover/rail:opacity-100");
    expect(SCROLL_RAIL_ARROW_CLASS).toContain("group-focus-within/rail:opacity-100");
    // The fade is Button's own transition (reduced-motion safe there).
    expect(SCROLL_RAIL_ARROW_CLASS).not.toMatch(/(^|\s)transition(-|\s|$)/);
    // The exhausted arrow stays focusable (aria-disabled, never disabled) and
    // dims only while the rail is hovered or focused: a plain aria-disabled
    // opacity would outrank the hidden state and show the arrow at rest.
    expect(SCROLL_RAIL_ARROW_CLASS).not.toMatch(/(^|\s)aria-disabled:opacity-/);
    expect(SCROLL_RAIL_ARROW_CLASS).toContain("aria-disabled:group-hover/rail:opacity-30");
    expect(SCROLL_RAIL_ARROW_CLASS).toContain("aria-disabled:cursor-not-allowed");
    // Snap rails align to the padded edge, or mandatory snapping scrolls the
    // first item in by the padding and lights the start fade on load.
    expect(SCROLL_RAIL_SCROLLER_CLASS).toContain("scroll-px-4");
  });

  it("keeps the scrolling-dialog recipe capped with a fixed header and a scrolling body", () => {
    // The content box caps and does not scroll itself, so the absolute close
    // button stays off the scrollbar; only the body scrolls.
    expect(DIALOG_SCROLL_CONTENT_CLASS).toContain("max-h-[calc(100svh-2rem)]");
    expect(DIALOG_SCROLL_CONTENT_CLASS).toContain("flex-col");
    expect(DIALOG_SCROLL_CONTENT_CLASS).not.toContain("overflow");
    expect(DIALOG_SCROLL_HEADER_CLASS).toContain("shrink-0");
    expect(DIALOG_SCROLL_BODY_CLASS).toContain("overflow-y-auto");
    expect(DIALOG_SCROLL_BODY_CLASS).toContain("min-h-0");
  });

  it("softens floating-surface shadows in light and keeps them in dark (design-system §1.4)", () => {
    expect(ELEVATION_TOKENS.light["--elevation-floating"].value).toBe(
      "0 25px 50px -12px rgb(0 0 0 / 15%)",
    );
    expect(ELEVATION_TOKENS.dark["--elevation-floating"].value).toBe(
      "0 25px 50px -12px rgb(0 0 0 / 50%)",
    );
    expect(SHADOW_SCALE.floating).toBe("var(--elevation-floating)");
  });

  it("keeps the missing-media tile on the fixed token pair (design-system §1.2)", () => {
    expect(MEDIA_FALLBACK_SURFACE_CLASS.split(" ")).toEqual([
      "bg-media-fallback",
      "text-media-fallback-foreground",
    ]);
  });

  it("gives home rail cards a fixed width at every breakpoint, so a sparse row cannot stretch one (design-system §3.2)", () => {
    for (const itemClass of [HOME_RAIL_POSTER_ITEM_CLASS, HOME_RAIL_ALBUM_ITEM_CLASS]) {
      expect(itemClass).toMatch(/(^| )w-\d+/);
      expect(itemClass).toMatch(/sm:w-\d+/);
      expect(itemClass).toMatch(/lg:w-\d+/);
      expect(itemClass).not.toMatch(/w-full|flex-1|grow/);
    }
  });

  it("derives stream mode ids from stream modes", () => {
    expect(STREAM_MODE_IDS).toEqual(STREAM_MODES.map((mode) => mode.id));
  });

  it("keeps notification and watch-room protocol values stable", () => {
    expect(Object.values(NOTIFICATION_TITLES)).toEqual([
      "movie_request",
      "album_request",
      "track_request",
      "other",
    ]);
    expect(Object.values(WATCH_ROOM_EVENT_TYPES)).toEqual([
      "room_snapshot",
      "playback_changed",
      "stream_changed",
      "member_joined",
      "member_left",
      "members_changed",
      "settings_changed",
      "movie_file_changed",
      "room_deleted",
      "room_access_revoked",
      "pong",
    ]);
    expect(Object.values(WATCH_ROOM_CLIENT_EVENT_TYPES)).toEqual([
      "play",
      "pause",
      "seek",
      "ping",
    ]);
  });

  it("uses shared default page sizes in query option keys", () => {
    expect(moviesLibraryQueryOpts(1).queryKey).toEqual([
      MOVIES_LIBRARY_KEY,
      1,
      MOVIES_PER_PAGE,
      "asc",
    ]);
    expect(moviesByGenreQueryOpts(7, 1).queryKey).toEqual([
      MOVIES_BY_GENRE_KEY,
      7,
      1,
      MOVIES_PER_PAGE,
      "asc",
    ]);
    expect(likedMoviesQueryOpts(1).queryKey).toEqual([
      MOVIES_LIKED_KEY,
      1,
      MOVIES_PER_PAGE,
      "asc",
    ]);
    expect(showsLibraryQueryOpts(1).queryKey).toEqual([
      SHOWS_LIBRARY_KEY,
      1,
      SHOWS_PER_PAGE,
      "asc",
    ]);
    expect(showsByGenreQueryOpts(7, 1).queryKey).toEqual([
      SHOWS_BY_GENRE_KEY,
      7,
      1,
      SHOWS_PER_PAGE,
      "asc",
    ]);
    expect(albumsPaginatedQueryOpts(1).queryKey).toEqual([
      ALBUMS_PAGINATED_KEY,
      1,
      ALBUMS_PER_PAGE,
    ]);
    expect(musiciansPaginatedQueryOpts(1).queryKey).toEqual([
      MUSICIANS_PAGINATED_KEY,
      1,
      MUSICIANS_PER_PAGE,
    ]);
    expect(searchCategoryQueryOpts("movies", " Casino ", 2).queryKey).toEqual([
      SEARCH_CATEGORY_KEYS.movies,
      "Casino",
      2,
      SEARCH_PER_PAGE,
    ]);
    expect(tracksInfiniteQueryOpts().queryKey).toEqual([
      TRACKS_INFINITE_KEY,
      TRACKS_INFINITE_PAGE_SIZE,
    ]);
    expect(playlistTracksInfiniteQueryOpts(3).queryKey).toEqual([
      PLAYLIST_TRACKS_KEY,
      3,
      PLAYLIST_TRACKS_PAGE_SIZE,
    ]);
    expect(likedTracksQueryOpts(1).queryKey).toEqual([
      LIKED_TRACKS_KEY,
      1,
      LIKED_TRACKS_PER_PAGE,
    ]);
  });
});
