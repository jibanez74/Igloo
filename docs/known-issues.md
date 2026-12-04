# Known issues

Problems found and deliberately left unfixed, each with enough detail to act on it without
rediscovering it. The Playback entry was still open on 2026-11-03.

When a fix lands, delete its entry in the same change. When adding one, put it under the section
it belongs to and cover:

- what happens, and where it was seen (source file, start position, device, date, commit);
- how to reproduce it;
- what is known about the cause, and what is not;
- where to look, or the options for a fix.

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

## Library scans

### A rename that only changes case leaves two rows on a case-insensitive filesystem

On a case-insensitive filesystem (macOS APFS, SMB/CIFS, exFAT or vfat mounts), renaming `the
beatles` to `The Beatles` keeps the old row and imports the files again under the new spelling.
The full scan pairs the new path with the old row, but the move is refused because a stat of the
old spelling still succeeds; a watcher run marks the old row seen the same way
(`server/cmd/internal/scanner/reconciliation.go` `ConfirmMissing`, `moves.go`, `changes.go`). Every
later cleanup finds the old path and keeps it, so each track is listed twice, with likes and
playlist entries split between the rows. Shared by every scanner; older than the new music scanner,
found in its final review on 2026-12-03 by reading the code. Options: count a path as missing when
its exact name is not in its parent folder's listing, or when it resolves to the same file as the
move's target.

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
Safari decodes AIFF: Chrome and Firefox show the player's playback error. Ogg Vorbis and Opus play
in Chrome and Firefox; whether a given Safari version plays them, and whether the TV app's Media3
player plays AIFF, was not checked. Decided on 2026-11-25 to scan AIFF anyway. Options: convert
AIFF to FLAC when it is streamed (Igloo's FFmpeg build has the FLAC encoder and muxer; seeking in a
converted stream needs thought), or have the web player test `canPlayType` and explain the
failure.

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

### Repeated Vorbis ARTIST, ALBUMARTIST and GENRE comments become one name

ffprobe joins a repeated Vorbis comment with `;`, and only `ARTISTS` is split on it
(`server/cmd/internal/scanner/music/resolution.go`, the artist and genre reads). A FLAC or Opus
file written by foobar2000 or MusicBee with two `ARTIST` comments gets one artist named `A;B`, two
`ALBUMARTIST` comments make an album artist `A;B` (and so an album of its own), and two `GENRE`
comments a genre `Rock;Pop`. Jellyfin splits these. Found in the final review of the new music
scanner on 2026-12-03 and left for its own change, because splitting `ALBUMARTIST` changes which
album such files belong to and needs an eval run over a real library first. Reproduce with
`metaflac --set-tag=ARTIST=A --set-tag=ARTIST=B`. Options: split the three tags on `;` for Vorbis
containers, at least when `ARTISTS` is absent, keeping known names that hold `;`.

### An album Apple stopped listing is never asked about again

An album whose files carry an iTunes collection id that Apple no longer lists records Apple's
outcome `not_listed`, and the scan's Apple candidates
(`server/sqlc/queries/music_metadata.sql`, the Apple lookup listing; `apple.go`) skip any album
with an Apple outcome unless it holds an Apple id with tracks still to pair. Tracks added later
from a collection Apple does list, as a re-bought album, therefore never reach Apple: the album
gets no Apple type, count or cover and never merges with that collection's album. Found on
2026-12-03 in the final review; not reproduced against the live catalog. Options: when a track
with an `apple_album_id` is saved, delete its album's unmatched Apple outcome, or list an
unmatched album again when one of its tracks carries another collection id than the one the
outcome recorded.

### Deleting an album during the scan's Apple pass fails the scan

The Apple pass reads a page of albums, asks Apple about them (3 s apart), then settles each one in
a transaction (`server/cmd/internal/scanner/music/apple.go`). An album an admin deletes in between
makes that transaction fail on the foreign key or a `:one` query's `sql.ErrNoRows`, which ends the
whole scan as failed; the albums after it wait for the next scan. Found on 2026-12-03 in the final
review, by reading the code. Options: check the album still exists at the start of the settle
transaction and skip it, or treat `sql.ErrNoRows` and foreign-key errors there as "album gone".

### Album searches by any user can hold the worker's MusicBrainz lookups back

`POST /api/music/album-search` (Request Album) is open to every signed-in user and sends its
MusicBrainz requests through the priority lane, which holds the background worker's requests to
that host while any priority request waits (`server/cmd/internal/providerhttp/providerhttp.go`,
`Pacer.Wait`). A client repeating searches back to back stalls the MusicBrainz and artist stages
without an error, so their breaker never trips. Each search is bounded to 10 s
(`albumSearchBudget`), and Fix match's requests to 10 s since 2026-12-03. Found on 2026-12-03 in
the final review. Options: a per-user rate limit on the album search, or the priority lane for
admins only.

### A new or changed album image waits for the next library scan

The library watcher reacts only to audio files, so adding, replacing or deleting a `cover.jpg` (or
any folder image the music worker reads) without touching a track changes nothing until the next
library scan, whose background pass reads every album again. Runs of changes also read only the
albums of the tracks they touched and of their folders' other tracks, as those folders are now: a
deleted track whose embedded picture was its album's cover leaves that copy in place until then, and
a track moved out of a folder it shared does not hand the folder's image to the album left there. Decided on 2026-11-25 for the phase 2 music scanner work
(`server/cmd/internal/scanner/music/localart.go`); reproduce by dropping a `cover.jpg` into a
scanned album folder with the watcher on. Options: let the watcher pass image files of a music
library through to a run of changes that reads only the album art stage. Until then, an admin's
Refresh Metadata on the album reads its art again.
