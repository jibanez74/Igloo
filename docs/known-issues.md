# Known issues

The Igloo backlog: open bugs, performance work and suspected problems in the server and the web
client, each with enough detail to act on it without rediscovering it. Entries were last checked
against the code on 2026-12-17 (dev 8ec85766). The Android TV client keeps its own backlog in the
IglooTV repository.

When a fix lands, delete its entry in the same change. When adding one, put it under the section
it belongs to and cover:

- what happens, and where it was seen (source file, start position, device, date, commit);
- how to reproduce it;
- what is known about the cause, and what is not;
- where to look, or the options for a fix.

Entries under "Unconfirmed" come from reading the code. Confirm one with a real run before you fix
it, then move it to its section or delete it.

## Playback

### A copy-video resume early in a late-audio source writes an unplayable Dolby init.mp4

Explicit E-AC-3/AC-3 audio is padded with silence back to output time zero, so a source whose
audio starts more than a segment after its video still gets a playable `init.mp4` at zero and
after a transcoded seek. A copy-video session past zero is not padded: its audio starts at the
keyframe the seek lands on, below zero, and `first_pts=0` would trim it. When such a session lands
more than one 4 s segment before the source's audio begins, the first segment closes before any
Dolby packet and the fMP4 muxer writes `init.mp4` without `dec3` or `mvex`, which Media3 cannot
play. Only a resume within the first seconds of a late-audio source does this, and no library file
can: on 2026-11-03 an ffprobe sweep of the 432 files in the movies library found the latest audio
start at 2.42 s (`marvel/Spider-Man.Into.the.Spider-Verse.mkv`). Reproduce with a lavfi fixture
whose audio input has `-itsoffset 10`, remuxed with `start=3`. Fix: pad to the measured landing
(`first_pts` of the landing minus the start, in samples), which needs `SeekLanding` to finish
before FFmpeg starts.

Left unfixed on 2026-11-03: no library file reaches it, and the fix would delay every copy-video
Dolby resume by the measurement (0.05–0.3 s). Reopen if a library sweep finds audio starting more
than 4 s after video, or a TV resume fails with an `init.mp4` that has no `dec3`.

### A subtitle track copy made from a read cut short is kept

Found by the council review of the subtitle fixes on 2026-12-17 and not seen in a library. FFmpeg
exits 0 when its input ends early: Igloo's build logs `File ended prematurely` and writes the
packets it reached. `extractSubtitleTrackToCache` (`server/cmd/api/subtitle_track_cache.go`)
publishes a Matroska copy on that exit code alone, so such a copy lacks the cues past the break,
and streams and WebVTT requests use it for as long as the source keeps its size, times, device
and inode. For a file that really is truncated the copy holds all there is. The case that matters is a read
that fails part-way on a network share and would succeed later, which is not measured: no test
here makes a read fail mid-file. Kept WebVTT is not affected, since the request does not keep
output from a run that logged an error. Fix: do the same for Matroska copies, and weigh that a
file which logs an error on every read would then be copied again for each stream.

### WebVTT cues with a literal `<` lose text in the browser

Measured with Igloo's FFmpeg and Chromium on 2026-12-17, during the council review of the
subtitle fixes; not seen in a library. FFmpeg's WebVTT encoder writes cue text as it decoded it
and does not escape `<` or `&`. A SubRip cue reading `1 < 2 & 3 > 2` comes out of `web.vtt`
unchanged, and a `<track>` then takes `< 2 & 3 >` for a tag and shows `1  2`. A WebVTT track in
Matroska whose cue reads `I &lt;3 you &gt; everybody` comes out as `I <3 you > everybody` and
shows as `I  everybody`. Markup FFmpeg writes on purpose (`<i>`, `<b>`, `<u>`) cannot be told
from literal text once it is in the output, so the fix belongs where the cue is encoded: escape
text in the WebVTT encoder of the `igloo-ffmpeg` build.

### The web client offers subtitle tracks the server cannot decode

Read from the code by the council review of the subtitle fixes on 2026-12-17 and not seen in a
library. `web/src/lib/constants.ts` lists only the image-based codecs (`BITMAP_SUBTITLE_CODECS`),
which Playback Settings disables and the subtitle language preference skips
(`web/src/lib/playback.ts`). `hdmv_text_subtitle`, `dvb_teletext` and `arib_caption` are offered
as text tracks and can be picked by language, but Igloo's FFmpeg has no decoder for them and
`web.vtt` answers `415`, so the player shows no cues and no message. Fix: list them in the web
client beside the image-based codecs, disabled under a label of their own, and skip them when
picking a track by language.

### Two seeks inside one settle window can lose the newer target

Read from the code on 2026-12-16 and not reproduced. In HLS mode, `VideoPlayer.tsx` holds a far
seek-bar seek for `HLS_SEEK_SETTLE_MS` (250 ms) before it reports the rebase. `elementSeeking` (the
element's `seeking` event) replaces the current seek run, except while a held run waits: then a
seek within `HLS_SEEK_NUDGE_TOLERANCE_SEC` (1 s) of the resting position is ignored as an hls.js
nudge. That is a distance check, so a PiP or native seek the viewer makes that close to rest is
ignored too, and the older far seek wins. If an in-page drag sets `currentTime` farther away and its
`seeking` event arrives after a far click has started a held run, the held run is replaced. `reportSeekRun` then sees a target inside the session and reports nothing, so the far
seek is lost. A PiP or native-scrubber seek in the same window behaves the same way, and the order
the events arrive in decides which target wins. The intended rule is that the viewer's latest input
wins. Ignore the page's own `currentTime` writes and `applyStartTime`, as nudges already are. Do not
cancel the run on every `seeking` event, because that drops far seeks. Where to look:
`elementSeeking`, `startSeekRun`, `reportSeekRun` and the imperative `seek`.

### Watch room: a seek during media recovery, and a pause the browser starts

Both were declined in #361. After an in-place hls.js media recovery, `handleEmptied` in
`useWatchRoomConnection.ts` queues the room's playback state until metadata loads. A viewer seek in
that window (`seek` in `WatchRoomPage.tsx`) clears the queue. If the element drops the early
`currentTime`, only the server's seek echo restores the target. Whether the element drops it needs
a browser run.

On the personal player, `viewerPausedRef` (`VideoPlaybackPage.tsx`) is set only by the viewer's
Pause (`pauseVideo`). A pause the browser starts (`onPause`) does not set it, so the page cannot
tell that pause apart from one that happened while the viewer still meant to play. Whether that
changes what happens after a mode switch (`switchModeAfterFailure`) has not been checked in a
browser.

### HEVC copy: two limits left for the real Mac check

Both were declined when #307 added `video_codecs=hevc`. hls.js 1.7 handles
`MEDIA_SOURCE_REQUIRES_RESET` internally and resets the element before any app listener runs, so the
position and play state cannot be saved first. The app has no listener for it. HDR support is read
once, when `web/src/lib/browser-capabilities.ts` loads (`matchMedia("(dynamic-range: high)")`), so
moving the window to another display does not change it. No Safari or Chrome run on a real Mac has
checked the HEVC path yet.

## Server

### A panic in a scanner goroutine stops the server

No non-test code under `server/cmd` calls `recover()`. chi's `middleware.Recoverer` covers HTTP
handlers only. The scan and watcher goroutines have no guard: `Launcher.launch` in `scanner/scanner.go`,
`RunWorkers` in `scanner/workers.go`, `lookups.startLocked` in `scanner/music/background.go`, and the
goroutines in `scanner/watch/` and `scanner/status.go`. A panic in any of them ends the process. One
case was found and fixed in #225 (an Apple album deleted between two queries indexed
`collections[0]`). Others remain possible wherever code assumes that rows read by separate
statements still agree. Fix: recover in each launcher, log the panic, and let the run finish as
failed. `Launcher.launch` must also reset `running` and call `finish`.

### The watch-room WebSocket joins the shutdown wait group without a check

`WatchRoomWebSocket` (`server/cmd/api/watch_room_ws.go`) calls `app.Wait.Add(1)` after the upgrade
without checking for shutdown. `Server.Shutdown` does not wait for hijacked connections, so a socket
upgraded just as shutdown begins can call `Add` while `shutdown.go` is already in
`app.Wait.Wait()`. That is the misuse `addWorkUnlessShuttingDown` (`hls_registry.go`) prevents for
the HLS and WebVTT paths (#363). The window is small: once `WatchRoomHub.Shutdown` sets `closed`,
`connect` refuses the client and the handler returns. Fix: take the same guard before the upgrade or
before `Add`.

### The movie scanner imports trailers and extras as movies

The movie walk (`scanner/movie/pipeline.go`, through `scanner.WalkRun` and `visitMediaFile`) filters
by video extension only. A local `Movie-trailer.mkv`, a `sample` file or an `extras/` folder next to
a film is scanned, matched and listed as a movie of its own. Nothing in the scanner looks for
"trailer", "sample" or "extras". The filter has to cover watcher walks (`walkChanges`) as well as
full scans. Document the rule in `docs/library-scanning.md`.

### The watch-room Origin check ignores forwarded headers

`isAllowedWatchRoomOrigin` (`watch_room_ws.go`) compares the `Origin` host with `r.Host` and
accepts http or https. A reverse proxy that keeps the Host header works. One that rewrites Host
(for example a path-based proxy or a different upstream port) has every WebSocket refused.
`TRUSTED_PROXIES` is used only for the client IP. `docs/openapi.json` documents the Host
requirement. Fix: when the request comes from a trusted proxy, read `X-Forwarded-Host` (and
`X-Forwarded-Proto`).

### FFmpeg can outlive a crashed server on macOS

On Linux, FFmpeg children get `Setpgid` and `Pdeathsig: SIGKILL`
(`internal/ffmpeg/process_attr_linux.go`), so they die with the server. macOS has no `Pdeathsig`
(`process_attr_darwin.go` sets `Setpgid` only). After a crash or SIGKILL, an HLS or subtitle FFmpeg
keeps running until its input ends. A clean shutdown is fine there, because it stops every session.
Options: on start, kill FFmpeg processes left over from a previous run, or have the child watch its
parent's pipe.

## Performance

### Two handlers make lookups that could be one query

`movie.Scanner.persistEnrichment` (`scanner/movie/persistence.go`) runs `GetMovieByPath`,
`GetMovieFileFingerprint` and `HasMovieTmdbRetry` one after another in its transaction.
`JoinWatchRoom` (`server/cmd/api/watch_room_handler.go`) runs `GetWatchRoomByID` and then
`IsWatchRoomMember`. Both were deferred in the query audits (#169, #226) because these paths are
rare. Each can be one sqlc query in `server/sqlc/queries`. Measure before and after, as those audits
did.

## Music

### Spotify matching does not use ISRCs

Albums and tracks are matched on Spotify, the optional backup the background lookups ask last, by
searching names, never by ISRC. MusicBrainz, asked first, does not use ISRCs either. The scanner stores the
ISRC tag (`music_track_metadata.isrc`, since 2026-11-25), but nothing matches on it, and
`spotify_types.go` does not decode `external_ids`, so a track whose title differs from Spotify's (a
translated title, different qualifiers) can stay unpaired, and an album whose title search misses
stays unmatched even though its tracks carry the codes that would identify it. Seen while triaging
leftovers on 2026-11-13.

Not known: whether Spotify still returns `external_ids` to Development Mode apps, which lost
popularity, followers and genres in February 2026; check with a live request first. A search with
the `isrc:` filter may work either way. Options: prefer an ISRC pairing in the Spotify stage's
track pairing (`pairAlbumTracks` in `scanner/music/spotify.go`), and, for an album the title search
misses, search one of its tracks with `isrc:` and take the hit's album; or look a track's ISRC up on
MusicBrainz (`/ws/2/isrc`) before either search.

### AIFF tracks play only in Safari

AIFF (`.aiff`, `.aif`) tracks are scanned and streamed as stored, with `audio/aiff`, and only
Safari decodes AIFF. In Chrome and Firefox the web player says "AIFF audio isn't supported in
this browser." (since 2026-12-10; before that it kept loading). Ogg Vorbis and Opus play in Chrome and
Firefox; whether a given Safari version plays them, and whether the TV app's Media3 player plays
AIFF, was not checked. Decided on 2026-11-25 to scan AIFF anyway. The fix left open is converting
AIFF to FLAC when it is streamed (Igloo's FFmpeg build has the FLAC encoder and muxer; seeking in a
converted stream needs thought).

### MP3 and M4A multi-value tags keep only their first value

ffprobe joins the values of a repeated Vorbis comment (FLAC, Opus, Ogg) with `;`, but returns only
the first value of an ID3 or MP4 multi-value tag. An MP3 or M4A `ARTISTS` tag therefore names one
credit and is ignored, so its credits come from splitting the `ARTIST` string, and its MusicBrainz
artist id list holds one id, which pairs only with a lone credit that does not read as several
names: a lone `A & B` credit gets no id rather than A's. An ID3v2.3 file whose tagger joined the
list with `/` (Picard's default for v2.3) is the exception: its one value holds the whole list,
and its ids pair with the credits when the value's `/` parts are the credits in order. ffprobe also
hides ID3's `UFID` frame, where Picard stores an MP3's MusicBrainz recording id. Accepted on
2026-11-25 rather than adding an ID3/MP4 tag reader next to `isobmff`; reproduce with any
Picard-tagged MP3 whose `ARTISTS` holds two names.

### A blank repeated ARTISTSORT value is lost, so the sort names shift

ffprobe drops a FLAC, Opus or Ogg comment whose value is empty, so a file with `ARTIST=Alpha One
feat. Beta Two` and the two comments `ARTISTSORT=` and `ARTISTSORT=Two, Beta` reaches the scanner as
the single sort value `Two, Beta`, which is indistinguishable from a sort written for the lead
alone, and Alpha One sorts as `Two, Beta`. Found by the council review of the music leftovers
branch on 2026-12-05, reproduced with the pinned ffprobe and a hand-built FLAC. Fixing it needs
the Vorbis comments read directly (a FLAC/Ogg comment reader beside `isobmff`), not through
ffprobe; `resolution.go`'s `sortGap` only sees a blank written inside one value (`A;;B`).

### A credit starting with His, Her or Their is never split

`companionCredit` (`scanner/music/credits.go`) treats any name of two or more words starting with
"his", "her" or "their" as a backing band (`Bill Haley & His Comets`). On Low's album,
`Low & His Name Is Alive` therefore stays a single credit. The reverse order splits only because the
possessive part is the album artist (`resolution_test.go`). Do not fix this by requiring a group
noun after the pronoun: real bands such as `His Comets`, `His Royal Canadians` and
`His Texas Playboys` have none. A fix needs a list of real cases first. The music scanner was closed
on 2026-12-05, and this was accepted then.

### Play events are sent once and never report a finished track

`AudioPlayerContext.tsx` checks every 5 s and records one play per track (`recordPlayEvent`)
once 30 s have played or the track reaches 80%. `completed` is `progress >= 0.8` at that moment, so
it is `false` for any track longer than about 37 s, and nothing is sent when a track ends. No server
query reads `completed` (`server/sqlc/queries/user_stats.sql` only inserts it), so nothing breaks
today. A stat built on it would be wrong. Fix: send a second report on `ended`, or drop the field.

### Reordering part of a playlist can tie positions

`ReorderPlaylistTracks` (`server/cmd/api/track_playlist_handler.go`) sets each listed track's
position to its index in `track_ids`. Tracks left out keep their old positions and can tie with
the new ones. Reads order by `position, id`, so a tie shows in insertion order, which may not be
what the user dragged. Duplicate ids are accepted, and the last index wins. `docs/openapi.json`
documents this. Fix: require the full track set, or renumber the omitted tracks after the listed
ones.

## Unconfirmed

### The music queue may be lost when a session re-check fails

`routes/_auth/route.tsx` re-checks the signed-in user on navigation once the cached user is more
than a minute old (`signedInUser`). On a non-401 failure (server down or unreachable) it throws, and
`errorComponent: AppLoadError` replaces `AuthLayout`. That unmounts `AudioPlayerProvider`, which
holds the queue in state, so the queue and the playing track would be lost. Check in a browser by
stopping the server while music plays and navigating after a minute. A fix would keep the player
above that route's error boundary, or handle the failure inside the shell.

### Other suspects from reading the code

Each needs a real run before it counts as a bug:

- **Direct-play stall guard in a hidden tab.** `useStreamWindow` starts a 10 s timer that only
  `loadedmetadata` cancels, without checking page visibility. A background tab where the browser
  defers media loading could fall back to remux for no reason.
- **Play after `ended` in HLS.** There is no replay handler. Play seeks to element 0, which is the
  session origin, so after a rebase it may restart from the origin instead of the title start.
- **Remux resume short of the saved position.** The HLS start is the saved position minus 10 s, and
  `X-Igloo-Actual-Start` corrects the offset, so the resume lands correctly if the header matches
  the keyframe FFmpeg used.
- **Safari rejecting music `play()`.** `playMediaElement` (`web/src/lib/audio-utils.ts`) swallows
  every rejection, including `NotAllowedError`, so the player stays paused without a message.
- **Safari fullscreen on teardown.** `useVideoFullscreen` exits WebKit fullscreen only on toggle and
  Escape. When the player unmounts it resets its own mode but never calls
  `tryWebKitVideoExitFullscreen`.
