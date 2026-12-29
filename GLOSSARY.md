# Igloo

A self-hosted media center: a home server that catalogs a library and streams it to browsers and TV clients.

## Playback

**HLS session**:
One FFmpeg run that writes a stream of a single title for one viewer or one **Watch room**, starting at a given position.
_Avoid_: transcode job, stream

**HLS playback decision**:
What an **HLS session** streams (profile, tracks, device, and whether video and audio are copied or encoded), decided from the stored streams, the request, the server's settings and its FFmpeg build.
_Avoid_: playback choice

**Stream window**:
The stretch of a viewer's or a **Watch room**'s playback that one stream serves: one title in one mode, with one audio track, from one start. Changing the mode or track, or seeking where the **HLS session** cannot follow, opens a new one; mode fallbacks and capacity retries are counted per window. A viewer's page opens its own; a room's are opened by the server, for every member at once.
_Avoid_: playback window, stream session

**Remux**:
An **HLS session** that copies the source video instead of encoding it, allowed only for a source whose stored streams pass the remux checks and whose segments pass a preflight or a stored **Remux safety verdict**.
_Avoid_: direct stream, passthrough

**Remux safety verdict**:
The stored judgment of whether a file's video can be copied into HLS segments, recorded when a preflight passes its full sample or finds an unsafe segment; a preflight that never completes records nothing.
_Avoid_: remux cache, validation result

**Browser capabilities**:
What the web client's browser can play: whether it plays HLS natively or through hls.js and whether that engine takes an HEVC copy (and whether the display supports HDR), both decided once per page load, and its answer for a file's direct-play type.
_Avoid_: browser support, feature detection

**Watch room**:
A shared, synchronized viewing of one title by several viewers; when it streams over HLS, they all share one **HLS session** at a time.
_Avoid_: party, group session

## Music

**Music queue**:
The tracks the music player moves through, opened by one start: an album, a playlist, a row in a list, Shuffle all or Play all. A new start or Stop ends it, and work still in flight for an ended queue is dropped. Shuffle all and Play all refill theirs as the listener nears the end.
_Avoid_: playlist (a saved list of tracks), now-playing list
