# FFmpeg and ffprobe in Igloo

This is the playback reference for clients and server contributors. Igloo uses ffprobe to persist technical metadata, FFmpeg to produce HLS and subtitle output, and HTTP file serving for direct playback. HLS transcoding and decoding remain works in progress; a configured encoder or a passing unit test does not establish playback support on every device.

The [OpenAPI contract](openapi.json) owns endpoint schemas, authentication, parameters, and response types. This guide explains how those endpoints work together. [Library scanning](library-scanning.md) covers catalog enrichment, provider matching, file management, the watcher, and artwork. Sections explicitly labeled **web client** describe the included React player's policies, not requirements imposed on other clients.

- [Binary strategy](#binary-strategy)
- [Probed metadata and cache invalidation](#probed-metadata-and-cache-invalidation)
- [Media identity and requests](#media-identity-and-requests)
- [Direct playback](#direct-playback)
- [Profiles and remux fallback](#profiles-and-remux-fallback)
- [Audio selection and encoding](#audio-selection-and-encoding)
- [Session lifecycle](#session-lifecycle)
- [HLS output and video processing](#hls-output-and-video-processing)
- [Hardware acceleration and HDR](#hardware-acceleration-and-hdr)
- [Timeline, seeking, and resume](#timeline-seeking-and-resume)
- [Readiness, HTTP responses, and recovery](#readiness-http-responses-and-recovery)
- [Subtitles](#subtitles)
- [Operational settings and budgets](#operational-settings-and-budgets)
- [Verification and maintenance](#verification-and-maintenance)

## Binary strategy

Production builds embed zstd-compressed FFmpeg and ffprobe payloads for Linux x64 or macOS ARM64. [`media-payloads/payloads.lock`](../media-payloads/payloads.lock) pins each payload by download URL and SHA-256:

Both platforms embed Igloo's own build of FFmpeg 8.1.3, which reports `8.1.3-Igloo`. The separate [igloo-ffmpeg](https://github.com/jibanez74/igloo-ffmpeg) repository builds it from upstream FFmpeg and upstream dependency sources (pinned to release tags where the project publishes a fitting one; igloo-ffmpeg's [`sources.lock`](https://github.com/jibanez74/igloo-ffmpeg/blob/media-8.1.3-igloo.6/sources.lock) names each pin and the reason for any untagged commit), and its `build.yml` workflow publishes both platforms in one GitHub release there (`media-8.1.3-igloo.6`). The only non-upstream code is the `tonemap_cuda` filter the NVIDIA HDR chain needs, which igloo-ffmpeg maintains (imported from Jellyfin's FFmpeg, with Igloo's fixes), and Igloo's fixes for [subtitle text](#webvtt), plus fixes backported from FFmpeg's `release/8.1` branch. The build carries only the encoders, muxers, filters, devices and protocols Igloo uses, listed in igloo-ffmpeg's [`verify/required-features.txt`](https://github.com/jibanez74/igloo-ffmpeg/blob/media-8.1.3-igloo.6/verify/required-features.txt). It keeps every decoder and demuxer except game, capture, still-image and telephony formats; the [igloo-ffmpeg README](https://github.com/jibanez74/igloo-ffmpeg#what-is-built) has the policy. A new FFmpeg component in an argument chain must be added to both lists there and shipped in a new release before Igloo can pin it.

- **Linux x64:** everything but glibc is linked in, and it needs glibc 2.28 or newer. For Intel QSV it loads the host's libva and libdrm on first use. CI runs the server tests against this build.
- **macOS ARM64:** only macOS's own libraries and frameworks are linked dynamically, it needs macOS 12 or newer, and it is signed ad hoc. VideoToolbox decode, `h264_videotoolbox` and `scale_vt` come from upstream FFmpeg. igloo-ffmpeg's CI builds and checks it on a GitHub macOS runner, a virtual machine with a paravirtualized Apple GPU, where `h264_videotoolbox` encode, the `scale_vt` HDR probe chain and VideoToolbox decode ran. Igloo playback on a real Apple Silicon Mac has not been verified.

Arbitrary system builds are not equivalent substitutes. The platform files are `server/cmd/internal/ffmpeg/ffmpeg_<platform>` and `server/cmd/internal/ffprobe/ffprobe_<platform>`, with `linux_amd64` or `darwin_arm64` as the suffix. `make build` first runs `make media-payloads`, which downloads a missing payload or one that differs from its pin and refuses a download whose SHA-256 does not match. A download that drops, or stalls below 1 KB/s for a minute, resumes where it stopped; the script gives up once five attempts in a row add no bytes, or when a retry would start more than an hour after the download began. It then regenerates the `.zst` files when needed. See [building from source](../README.md#build-a-production-binary).

Before the Linux switch on 2026-11-05, Igloo's build was compared with Jellyfin's `8.1.3-Jellyfin` (the macOS build was compared on synthetic fixtures only, with no differences in the fields Igloo reads):

| Check | Result |
| --- | --- |
| ffprobe, 3,804 library files | No differences in any field Igloo reads |
| Subtitles | Identical WebVTT, SubRip and Matroska subtitle output |
| Server tests (`make check`) | Pass |
| CPU HLS | The same remux, fallback, software tone-mapping, seek and audio behavior, at the same speed |
| NVIDIA (GTX 1660 SUPER, driver 580) | The same NVENC and CUDA probe results, speed and picture for the SDR `scale_cuda` and HDR `tonemap_cuda` chains |

Jellyfin's Intel QSV and VA-API fixes are not in Igloo's build. Both builds failed QSV the same way on the one Intel test host, so QSV success on Igloo's build is unverified. igloo-ffmpeg's [`verify/`](https://github.com/jibanez74/igloo-ffmpeg/tree/main/verify) has the comparison scripts for the next version bump.

[`mediabin`](../server/cmd/internal/mediabin/mediabin.go) extracts embedded binaries into `os.UserCacheDir()/igloo/bin/<binary>-<hash>/`, using the first 16 hexadecimal characters of the compressed payload's SHA-256. Reuse checks the executable against its `.sha256` marker. A newly extracted cache entry prunes older entries for that binary. Cache failure falls back to a randomized operating-system temporary directory. One [`Binary`](../server/cmd/internal/mediabin/binary.go) singleton per wrapper resolves, verifies and owns that extraction; Cleanup removes fallback directories and resets the singleton; cached executables remain.

Development and tests use `externalbin`, resolving an explicit override or a command on `PATH`; see the [settings table](#operational-settings-and-budgets). Either must be Igloo's pinned build (`make media-bin` links it), because the options below are passed without probing. An invalid override fails validation without falling back. Embedded builds ignore overrides. Make's development/test prerequisites independently require `ffmpeg` and `ffprobe` on `PATH` even when overrides are supplied.

Both wrappers verify executability with `-version` before accepting their singleton. FFmpeg then inventories encoders, filters and hardware methods. Options the pinned build always has (read-rate pacing, the HLS muxer's `temp_file`, the NVENC/QSV encoder and CUDA/QSV filter options) are passed without probing. Selected hardware paths also receive runtime probes, as described under [hardware acceleration](#hardware-acceleration-and-hdr). Startup does not prove every codec, decoder, filter, or source combination usable.

A capability check that fails does not stop startup. Each one is logged once as `ffmpeg check failed at startup` with FFmpeg's own reason, and only the paths that need it are off. The NVENC and QSV encode checks keep their error in the device fallback reason instead, since a build lists those encoders on machines without the hardware. When the encoder list itself cannot be read, no other check runs and the fallback reason is `ffmpeg could not list its encoders`.

A check that did not answer in time, on a cold disk or while the GPU driver was loading, is repeated once in the background with more time. The server already serves requests meanwhile and uses the hardware from the next session on when the second try passes; the log then shows `repeated the ffmpeg checks that timed out at startup` with the configured and effective devices. A check that answered, whether it passed or failed, is not repeated until the next start.

Every FFmpeg and ffprobe run starts through [`mediabin.Command`](../server/cmd/internal/mediabin/binary.go). On Linux the kernel ends it when the server crashes or is killed; macOS has no such signal, so there it runs to its own end. Playback, subtitle, cover and seek-measurement runs also get their own process group, so a terminal Ctrl-C reaches only the server, which then stops them in order. The version, capability and metadata probes stay in the server's group.

## Probed metadata and cache invalidation

The [ffprobe metadata reader](../server/cmd/internal/ffprobe/ffprobe_metadata.go) runs the following for movies and TV files:

```text
ffprobe -v quiet -print_format json -show_streams -show_format -show_chapters <file>
```

Music uses `GetAudioMetadata` with a restricted `-show_entries` list (`format=duration,bit_rate:format_tags:stream=index,codec_name,codec_type,profile,channels,channel_layout:stream_disposition=attached_pic:stream_tags`). The stream index, the `attached_pic` disposition and the `comment` stream tag (`Cover (front)` in MP3 and FLAC) pick the [embedded album art](#embedded-album-art) the track carries. Both calls inherit scan cancellation and have the probe budget in the [settings table](#operational-settings-and-budgets). Caller cancellation and probe timeout are reported separately. Results without streams are rejected; music additionally requires an audio stream and uses the first one. Embedded artwork alongside audio is accepted.

Music files are `mp3`, `flac`, `m4a`, `opus`, `ogg`, `aiff`/`aif`/`aifc` and `wav`, streamed as stored with `audio/mpeg`, `audio/flac`, `audio/mp4`, `audio/ogg`, `audio/aiff` and `audio/wav`; nothing is transcoded. Only Safari decodes AIFF, so the web player asks for an AIFF track with `format=wav` elsewhere: [`aiff.WAV`](../server/cmd/internal/aiff/wav.go) puts a WAV header before the file's own samples and reorders their bytes as they are read, so ranges and seeks work without FFmpeg or a copy on disk. AIFF-C with compressed samples answers `415`, and so does a file with more than two channels, whose speaker order the two formats do not share. The player names a format the browser cannot play. Music tags are read from the container's tags. Opus and Ogg files fill each one the container leaves blank from the first audio stream's tags, since the Ogg muxer writes Opus and Vorbis comments on the stream and `format.tags` is empty there; other containers ignore stream tags, so an MP4 track's own name never becomes a title. A total after the slash that is negative counts as none. Besides the display tags, the scanner reads the compilation flag (`compilation`), the track total (inside `track` as `3/12`, else Vorbis `TRACKTOTAL`/`TOTALTRACKS`; a disc total is not read), ISRC (`isrc`, or ID3's raw `TSRC`), label (`label`, ID3's `publisher`, Vorbis `ORGANIZATION`), the multi-value `ARTISTS` tag, and the MusicBrainz release, release group, artist, album artist and recording ids, which Vorbis spells `MUSICBRAINZ_ALBUMID` and ID3 `TXXX`/MP4 freeform tags `MusicBrainz Album Id`; separator removal makes them one key. ffprobe joins the values of a repeated Vorbis comment with `;`, but keeps only the first value of an ID3 or MP4 multi-value tag and does not expose ID3's `UFID` frame, which is where Picard puts an MP3's recording id. So in a FLAC, Opus or Ogg file the scanner splits `ARTIST`, `ARTISTSORT`, `ALBUMARTIST` and `GENRE` on `;`: each `ARTIST` value is a credit unless `ARTISTS` lists the credits, listed credits take the `ARTISTSORT` values in order when there is one for each, the `ALBUMARTIST` values name one album artist (`A & B`, `A, B & C`), and each `GENRE` value is a genre. In any other container a `;` is part of the tag's one value.

Movie and TV imports require accepted moving video. [`ClassifyStreams`](../server/cmd/internal/scanner/streams.go) excludes `attached_pic` streams and PNG/GIF/BMP video; moving MJPEG is accepted. Persisted indices remain the **absolute ffprobe stream indices**, even when audio or excluded artwork precedes video. The [schema](../server/sqlc/schema.sql) defines the complete stored fields: container and duration, chapters, video dimensions/profile/level/pixel format/bit depth/frame rates/color/field order/rotation/Dolby Vision configuration, audio channels/layout/sample rate, and track language/title/dispositions.

Rotation comes from display-matrix side data: an explicit zero is distinct from a missing matrix (`NULL`). The Dolby Vision profile and base-layer compatibility id come from the `DOVI configuration record` side data; a stream without one stores `NULL` for both, so profile 5's compatibility id 0 stays distinct from no Dolby Vision. Subtitle `is_forced` comes from the forced disposition or from a title that names the track as forced: “forced” as a whole word, case-insensitive (“Forced”, “English (Forced)”, “ENG.FORCED”), unless the word just before it is “non”, “not”, or “no”. Many releases mark forced tracks only in the title, and clients' default subtitle rules read `is_forced`. Format and stream tag aliases are selected deterministically: canonical spelling, case-insensitive spelling, then equivalent keys with separators removed, with lexical tie-breaking. Distinct aliases retain precedence (`language` before `lang`, for example); empty and non-string values are ignored. Music language uses the first audio stream, falling back to the format tag when absent or `und`; explicit `zxx` remains meaningful.

HLS planning reads persisted stream metadata rather than probing the whole file on every request. Playback still runs short probes to [measure where a copy-video session starts](#timeline-seeking-and-resume) and for [cached subtitle conversion](#webvtt). Technical-details responses expose filenames and technical fields without absolute library paths. Chapters are normalized against file duration.

Committed technical file changes invalidate runtime playback data: direct-stream lookups, stored-stream caches, HLS sessions, WebVTT output, and subtitle track copies; technical replacement also removes persisted remux verdicts. Invalidation is file-scoped for combined episodes. A file renamed to other episode numbers also evicts the direct-stream lookups of the episodes it no longer backs. WebVTT generations are captured before source metadata is read; invalidation prevents older extractions from repopulating the cache or sharing work with newer requests. Subtitle requests also capture the track cache's invalidation sequence before reading the source and subtitle rows: the [track cache](#subtitle-track-cache) admits no lookup and no new copy from a request that began reading a file's rows before that file's latest invalidation. Unchanged files retain caches, and metadata-only provider retries do not rebuild technical rows or invalidate playback. Persisted remux verdicts are additionally checked against fingerprints containing file identity, size, update timestamp, stream index, relevant stream properties, and producer identity. See [file-change detection](library-scanning.md#file-change-detection) for what constitutes a technical change.

### Embedded album art

A track's embedded picture is the attached picture whose comment says `Cover (front)`, else one whose comment mentions a cover, else the first; the walk stores its stream index. The music [background worker](library-scanning.md#background-lookups-and-local-album-art) copies it, for an album with no cover image in its folders, with [`ExtractAttachedPicture`](../server/cmd/internal/ffmpeg/ffmpeg_cover.go):

```text
ffmpeg -hide_banner -nostdin -v error -y -i <track> -map 0:<index> -c copy -frames:v 1 -f image2 -update 1 <temporary file>
```

A stream copy of the one packet needs no encoder, and `image2` (allowlisted in Igloo's build) writes its JPEG or PNG bytes unchanged; `-update 1` names one file rather than a sequence. Each run has 60 seconds and inherits the worker's cancellation. The temporary file sits in a `.tmp-embedded-` folder of its own in the system's temporary directory, away from the static directory's managed folders, which FFmpeg, writing by path, could otherwise be led out of; it is sniffed and size-checked like a downloaded image before its bytes become the copy, and the folder is removed after each run.

## Media identity and requests

Use `/api/movies/{id}` for a movie or `/api/shows/episodes/{id}` for an episode. Both expose technical details, direct streaming, personal HLS, subtitles, and watch progress through the same playback implementation. Trailer pre-roll and watch rooms are movie-only.

An episode ID identifies the logical episode in URLs, personal HLS keys, and per-user progress. Its playback source is the linked `show_files` row with the lowest file ID when duplicate copies exist. A combined file can back multiple episodes: each episode addresses the **whole file**, with no inferred episode boundaries or offsets. The episodes retain independent progress. Remux verdicts and subtitle caches share work by physical file; media kind separates movie IDs from show-file IDs. The episode detail's `next_episode` skips metadata-only episodes and episodes whose selected playback file is the file just played, follows listing order with specials last, and includes the requesting user's progress.

A personal HLS request, for a file with audio, looks like:

```text
GET /api/movies/42/hls/remux/playlist.m3u8?playback_session=550e8400-e29b-41d4-a716-446655440000&start=120&audio_track=0
```

`playback_session` must be a UUID. `start` is required, in nonnegative whole seconds. `audio_track` is required when audio exists and must be absent for video-only media. [Audio](#audio-selection-and-encoding) defines track ordinals and the optional explicit profile pair. The optional `video_codecs=hevc` declares that the client decodes HEVC from fMP4, which lets a remux copy HEVC (see [remux fallback](#profiles-and-remux-fallback)). `reload` is an opaque value echoed into asset URLs, not a cache-key component. `keepalive=1` has the refresh-only meaning defined under [session lifecycle](#session-lifecycle).

Authenticate every request with a session cookie or device bearer token, including manifests, initialization files, segments, and subtitles. Playlist URLs contain no credentials. Follow the rewritten asset URLs exactly: they carry the normalized session start, UUID, selected audio, explicit audio profile and `video_codecs` when present, and reload value. An effective profile or actual-start header does **not** change the URL key.

Watch-room URLs use `/api/watch-rooms/{id}/hls/playlist.m3u8`, `/hls/{filename}`, or `/stream`. The room owns its mode and selected tracks. Membership is checked on requests, with successful results cached for the duration in the [settings table](#operational-settings-and-budgets) and dropped when the owner changes the members or a member leaves; an unknown room and a nonmember both receive `403`, and a room deleted while a request waits receives `404`. Room asset lookup uses the room ID and ignores query parameters. Audio/subtitle pins retain stream index and optional language: drift after a rescan returns `409` on the applicable manifest/direct-stream checks and requires recreating the room with current tracks. Asset requests do not perform those pin checks. See OpenAPI for the precise per-route rules.

## Direct playback

The original-file `/stream` endpoints do not start FFmpeg, select tracks, enforce browser codec eligibility, or transcode. Clients decide whether their player can use the original file. Range and conditional behavior is documented under [HTTP responses](#http-responses).

**Web client:** [`getAvailableModes`](../web/src/lib/playback.ts) permits direct playback only after these checks:

- MP4 MIME type (`video/mp4`, including scanned `mp4`/`m4v`), using the project's deterministic container-to-MIME mapping.
- An accepted H.264 video stream passing the [video safety gate](#profiles-and-remux-fallback).
- First audio codec in `aac`, `mp3`, `opus`, `vorbis`, or `flac`, when audio exists. This allowlist is a policy, not a universal browser-support guarantee.
- Unambiguous audio defaults: with multiple streams, no default flags or exactly one on the first stream. A non-first default or multiple defaults prevents direct playback.
- A nonempty `canPlayType` result for a codec string derived from the stored metadata. This probe may narrow, but never expand, the static eligibility rules.

The web player waits for technical details before requesting media. Failed details show a retryable UI error. A decode error, unsupported-source error, or metadata-load timeout triggers one switch to remux per stream window, preserving position and selected tracks. Selecting non-first audio also requires HLS; see [audio selection](#audio-selection-and-encoding).

Watch-room creation enforces the same static rules: container, video, first-track selection and disposition, and the first audio codec against the same allowlist (`helpers.IsBrowserDirectPlayAudio`, kept in sync with `BROWSER_COMPATIBLE_AUDIO_CODECS`). It cannot run members' browser probes, so a room accepted by the server still does not prove that every member's browser can play it directly.

## Profiles and remux fallback

[`hls_profiles.go`](../server/cmd/internal/helpers/hls_profiles.go) owns the profile ladder. Each request selects one rendition; the server does not provide an adaptive master playlist.

| Profile | Video bitrate / maxrate | Buffer | Target height |
| --- | ---: | ---: | ---: |
| `2160p_16mbps` | `16M` | `32M` | 2160 |
| `1080p_8mbps` | `8M` | `16M` | 1080 |
| `1080p_6mbps` | `6M` | `12M` | 1080 |
| `1080p_4mbps` | `4M` | `8M` | 1080 |
| `720p_3mbps` | `3M` | `6M` | 720 |
| `remux` | Source video copied | — | Source height |

The remux video gate accepts H.264 (`h264`, `h.264`, `avc`, or `avc1`) for every request and rejects any of:

- Stored bit depth above 8.
- A nonempty pixel format outside `yuv420p`, `yuvj420p`, `nv12`, `nv21`.
- A codec profile containing `10`, `4:2:2`, `422`, `4:4:4`, or `444`.
- Interlaced field order `tt`, `bb`, `tb`, or `bt`.

HEVC (`hevc`, `h265`, `h.265`) passes the gate only for a request with `video_codecs=hevc`, a client's statement that it decodes HEVC from fMP4; without it every HEVC source falls back, as before. Such a request rejects HEVC with any of:

- Stored bit depth above 10.
- A nonempty pixel format outside `yuv420p`, `yuv420p10le`.
- A nonempty codec profile other than `Main` or `Main 10` (`Rext` covers 4:2:2, 4:4:4, and 12-bit).
- Interlaced field order, as above.
- A Dolby Vision base-layer compatibility id other than 1 (HDR10), 2 (SDR), 4 (HLG), or 6 (Blu-ray HDR10). Profile 5 reports 0: it has no base layer whose colors are right without Dolby Vision reshaping.

HDR is not a gate criterion, and copied video keeps its HDR10 or HLG signalling: the client renders it, or tone-maps it for an SDR display. The copy is written with `-tag:v hvc1`, because FFmpeg's default `hev1` sample entry is refused by Safari. It is written without `-strict unofficial`, so FFmpeg writes no `dvcC`/`dvvC` box: a client plays a Dolby Vision profile 7 or 8 stream as plain HEVC from its base layer, and the RPU (NAL type 62) and profile 7's enhancement layer (type 63) stay in the bitstream, where HEVC decoders ignore them. `video_codecs` is part of the personal session key and propagates onto asset URLs, but it changes only what a remux may copy: transcodes always encode H.264, and watch rooms never copy HEVC. Its values are listed in OpenAPI.

Absent pixel format, bit depth, profile, or field order does not itself reject the source. Unknown field order is treated as progressive. The web client keeps its own copy of the H.264 and HEVC rules (`web/src/lib/playback.ts`, `web/src/lib/hevc-copy.ts`); changes must keep the copies aligned. It offers remux of an HEVC source, and sends `video_codecs=hevc` on that remux and on no other profile, only when the engine that plays the stream reports HEVC Main 10 in `hvc1` (`video/mp4; codecs="hvc1.2.4.L153.B0"`; neither gate checks `codec_level`, so a source above level 5.1 relies on the decode fallback below): `MediaSource.isTypeSupported` for hls.js, `canPlayType` answering `probably` for a native HLS engine. For an HDR source (`smpte2084` or `arib-std-b67`, or, with no stored transfer or an `unknown`/`unspecified`/`reserved` one, a Dolby Vision base layer 1, 4, or 6) the display must also match `(dynamic-range: high)`: the server does not tone-map a copy, and a browser's own tone mapping for an SDR display is not relied on; otherwise the source keeps only transcodes, which tone-map to H.264 SDR when the stored transfer is PQ or HLG (a Dolby Vision source with no stored, or an `unknown`/`unspecified`/`reserved`, transfer is transcoded without tone mapping, as before). Both answers are read once per page load (`web/src/lib/browser-capabilities.ts`), so a window moved to another display keeps its first answer until a reload. A source whose height is below every transcode tier keeps the 720p transcode beside an HEVC remux. Watch rooms never offer it. When a declared remux request fails to decode (the element's decode or unsupported-source error, or a fatal hls.js media error after its one recovery, whichever comes first), playback switches once per stream window to the transcode the viewer's defaults pick, at the same position or where a seek made during the recovery ends, and cancels a pending session retry; lost-session reports and settled seeks (from the controls or the element) from the failed stream are ignored until the switched-to stream replaces its player, and a pending seek rebase is cancelled. The transcode plays only if the failed stream was playing or a play was pending; after an hls.js recovery, which reloads the element, the position and play state are the ones from before that recovery, whether hls.js or the element then reports the failure; a Play pressed on the reloaded element also counts, and a Pause with no Play pressed or played after it cancels the play. A declared stream is its own stream window, so nothing measured on an undeclared session of the same mode and start carries over. When the effective profile shows the server already transcoded the remux, the notice does not name HEVC. Audio processing is independent of video copy/transcode and is defined [below](#audio-selection-and-encoding).

Every explicit Dolby session waits for a complete `init.mp4` before publication. The server requires `moov/mvex` and checks the audio track’s sample description for `ac-3/dac3` or `ec-3/dec3`, matching the requested codec. This check runs even with a cached safe video verdict. Invalid initialization leaves the video verdict untouched. Igloo removes the failed output and tries a transcode for a remux request. Invalid transcode initialization returns a sanitized `500` and releases the session. Assets from either failed attempt are unavailable.

Eligible remux video undergoes fMP4 preflight unless a matching persisted verdict exists. The validator waits for initialization and the sample of complete fragments specified in the [settings table](#operational-settings-and-budgets), then checks that every video sync sample begins with a random-access picture: an IDR slice for H.264 (`avc1`/`avc3`), an IRAP picture (BLA, IDR, or CRA, NAL types 16 to 21) for HEVC (`hvc1`/`hev1`). Blu-ray HEVC starts most GOPs with a CRA; its RASL leading pictures reference the previous GOP, and decoders drop them when playback starts at that CRA, as the HEVC specification requires. A clean early exit with at least one complete fragment can validate a shorter sample: a safe short sample applies only to that session; an unsafe result is persisted. A full sample can be validated even if FFmpeg subsequently fails. A timeout, empty clean exit, or premature failed exit falls back without storing an unsafe verdict. If an explicit-audio resume starts before its seek measurement succeeds, it runs without the [late-audio pad](#timeline-seeking-and-resume). Late audio can then leave the first segment without a fragment, so that failure also triggers fallback without a cached verdict. A missing fragment in any later segment still produces a cached unsafe verdict.

Verdicts are keyed by file and stream, with the fingerprint described under [cache invalidation](#probed-metadata-and-cache-invalidation). Producer identity includes the parsed FFmpeg version and `remuxVerdictProducerRevision`, which must change when relevant arguments or validation change. The sampled fragments start at the session's offset. A safe persisted sample does not prove all later GOPs safe; copy-video playlists never advertise independent segments.

When the gate or preflight rejects remux, fallback selection proceeds as follows:

1. Pick the tallest configured height no greater than the source height; use the lowest profile if the source is shorter than the ladder.
2. At that height, select the highest bitrate no greater than the stored video bitrate. Unknown bitrate uses the richest profile; a bitrate below all entries uses the cheapest at that height. Missing video bitrate falls back to `file size × 8 / duration`, an estimate that includes audio and container overhead.
3. Apply the effective device height cap and configured upload-bandwidth headroom from the [settings table](#operational-settings-and-budgets). If nothing fits, use the lowest profile; this is a minimum, not a guarantee of fitting a very slow link.

Explicit transcode requests receive the height cap only. Fallback keeps the original `/hls/remux/` URL and requested audio profile; `X-Igloo-Effective-Profile` identifies the profile actually run. A capacity retry reuses the planned fallback without repeating preflight within that request.

## Audio selection and encoding

`audio_track` is the zero-based **ordinal** in the audio rows ordered by `stream_index`, not an absolute ffprobe index. Subtitle `trackIndex` follows the corresponding subtitle ordering. FFmpeg receives the resolved absolute indices:

```text
-map 0:<video_stream_index> -map 0:<audio_stream_index>
```

Video-only sources omit the audio map and all audio codec options. The web client resolves any non-first audio selection in direct mode to remux, whether that selection came from a preference, saved settings, or a URL. A transcode selection keeps its mode. Raw file serving itself cannot enforce a player's track choice.

### Default audio mode

With neither explicit audio parameter, a selected AAC stream whose scanned profile is confirmed as LC is copied (`-c:a copy`), retaining its channels. Every other codec, non-LC AAC profile, and unknown AAC profile is encoded with `-c:a aac -ac 2 -b:a 320k`. No output sample rate is explicitly set in this mode. Copied multichannel AAC still requires a capable client/output device.

This is active default behavior, including watch-room HLS. Its internal key/log token `legacy` does not mean deprecated.

### Explicit audio profiles

Personal movie and episode HLS accept, together:

```text
audio_codec=ac3&audio_channels=6
```

Allowed codecs are `ac3` and `eac3`; allowed channel ceilings are 2 and 6. Supplying only one parameter, an invalid value, or a pair on video-only media returns `400`. `aac` is not an explicit option. Explicit mode always encodes, even when the input is AAC-LC or already the requested Dolby codec.

The server resolves output channels to `min(source channels, requested ceiling)` and encodes at 48 kHz. A missing/nonpositive stored channel count returns `422`. A requested encoder missing from the capability inventory returns `500` before allocating the output directory or a video-transcode permit. When FFmpeg could not list its encoders, the session is tried anyway, as the default AAC path is; if the encoder is missing after all, FFmpeg fails and the answer is still `500`. Encoder presence is not a per-source runtime test.

| Codec | Mono | Stereo | 3–4 channels | 5–6 channels |
| --- | ---: | ---: | ---: | ---: |
| AC-3 | 192k | 384k | 448k | 640k |
| E-AC-3 | 192k | 384k | 512k | 768k |

The resolver retains or derives a layout name and supplies it to `aresample` as `out_chlayout` and to the encoder as `-ch_layout:a`. Explicit encoding sets `lfe_mix_level=0.70710678` and `rematrix_maxval=1`: stereo downmixes include center, surround, and LFE content, with a normalized mixing matrix to avoid clipping. Sources within the requested ceiling retain their channel count, and their layout when AC-3/E-AC-3 support it (`mono`, `stereo`, `2.1`, `3.0`, `3.0(back)`, `3.1`, `4.0`, `quad`, `quad(side)`, `4.1`, `5.0`, `5.0(side)`, `5.1`, `5.1(side)`); another layout (`6.0`, `hexagonal`), a missing one, or one whose channel count disagrees with the stored count is remixed to the standard layout for the count. Sources above the ceiling are mixed to stereo or 5.1. The encoder is never given `-ac`: with a channel count alone it picks its own layout for that count, which turned `2.1`, `3.1`, and `4.1` sources into layouts without LFE. Encoders can normalize layout labels (for example, `5.1` to `5.1(side)`), so exact source layout labels are not guaranteed.
When the first timestamp fits the [silence budget](#timeline-seeking-and-resume), explicit encoding pads to output time zero on exact starts, or to the measured landing on late copy-video resumes. Both paths first mix to the output layout and 48 kHz planar float samples. The silence buffer therefore holds at most six channels at 48 kHz even for a 192 kHz 7.1 input. Planar float matches the Dolby encoder and avoids rounding between filters. The second filter uses `max_soft_comp=0.02:first_pts=N:min_hard_comp=0.25:min_comp=0.005`. At any input rate this allows up to 2% soft correction for drift, ignores differences below 5 ms, and fills or trims substantial discontinuities at the 250 ms threshold. A one- or two-second hole therefore preserves the position of later sound. The pinned build retains aligned packet checksums and produces no audible breaks in the 150 ms jitter and 1% drift fixtures. Ordinary copy-video resumes keep the plain filter. Default AAC behavior is unchanged.

The startup measurement cannot predict later gaps. Padded Dolby sessions set `-max_alloc 83886080` throughout playback to bound the growing silence buffer. This caps each FFmpeg allocation, including video allocations. The limit accommodates a 10-bit 8192×4320 luma plane before scaling. Larger individual allocations can still fail. Total memory also depends on the decoder, encoder and queued packets. The amount of silence that fits depends on sample rate, format and channel count. The pinned resampler can log a failed timestamp correction and keep encoding with incorrect timing. Igloo monitors stderr and stops the process on that diagnostic or loss of the monitor. A known correction failure ends preparation without retrying, prevents finalizing a partial playlist and blocks further asset delivery through the existing HLS failure response.

The normalized codec/ceiling pair participates in the personal session key and every rewritten asset URL, including after video fallback. Successful manifest headers describe the session's audio: `X-Igloo-Effective-Audio-Codec`, `-Channels`, and `-Bitrate`. Copied AAC uses stored source values; unavailable channel count or bitrate is omitted. Video-only sessions omit the audio headers. These are diagnostics; inspect the media for decoding, and do not expect a `CODECS` attribute or an audio rendition group in the media playlist.

## Session lifecycle

[`hls_session.go`](../server/cmd/api/hls_session.go) owns HLS processes and output directories independently of the manifest request. A personal cache key includes authenticated owner, media kind/ID, requested profile, audio ordinal/mode, declared video codecs, playback UUID, and effective normalized start. Concurrent identical creations share work only within that owner. If the initiating request is canceled, a live follower retries creation under its own context, with a bounded attempt count in the [settings table](#operational-settings-and-budgets).

Admission reserves a personal slot before starting FFmpeg; cached and in-flight sessions both count, including remux. At the cap, the owner's cached personal sessions are evicted in LRU order. If reservations occupy every slot, admission returns the capacity response described under [HTTP responses](#http-responses). A successful creation exchanges its reservation for a cache entry; failure releases it. Rooms and other owners are never personal-cap eviction candidates.

Superseded windows (same owner, media, and playback UUID, across profile, audio, and start changes) keep serving through admission and do not count against the cap, for this start or any other start of the owner admitted while it is in flight, since its reservation counts in their place. Creation retires them once its plan succeeds and before FFmpeg starts, so a replacement that fails to plan (an invalid audio selection, missing stream metadata, an unavailable encoder, a canceled request) leaves the previous window playing; a replacement whose FFmpeg then fails to start has already ended it. FFmpeg is stopped synchronously to release its permit; output deletion normally runs in the background, but stays synchronous under storage pressure.

When starts of one window overlap (quick successive seeks), the newest start wins: starts are ordered when they are admitted, and once a start's plan succeeds it also cancels the window's older starts still in flight. One parked for a permit or waiting on its remux preflight stops at once, and one whose FFmpeg already runs is stopped instead of published when it finishes, so it can never retire the newer session. An overtaken request answers the manifest `404` for a replaced session and is logged at info level; a request arriving after that for an overtaken start begins a new one instead of joining it.

### Capacity and storage

Video encoders determine the limiter pool: `libx264` uses CPU capacity; hardware encoders use hardware capacity. Copy-video sessions hold neither permit, even when converting audio. A hardware encoder using software filters still counts against the hardware pool and can impose substantial CPU load. Permits are released when FFmpeg exits, while completed output can remain cached. A transcode [paused by the throttle](#run-ahead-throttling) keeps its permit: the process still holds its encoder session and memory, and it resumes without waiting for capacity. The permit is still released only when FFmpeg exits, and time spent stopped counts: while a client keeps a throttled session alive, including a player left paused (its keepalive refreshes the session), its FFmpeg does not reach the end of the file and keeps the permit, where an unthrottled one finished early and released it. Size the transcode limits with that in mind.

A personal request denied an encode permit can reclaim its owner's idle, still-running session in the same pool, then wait for a permit using the budget in the [settings table](#operational-settings-and-budgets). Rooms, other users, completed encodes, copy-video sessions, and fresh sessions are excluded from this reclaim. Room creation/warm-up never waits for a permit; failed warm-up removes the newly created room and returns the relevant error.

New HLS output requires the free-space floor in the settings table. Failure to measure free space is not treated as a full disk. This is an admission check, not a reservation or a continuous guarantee: a session keeps every segment it writes; a throttled transcode writes up to the pause mark past the furthest requested segment, plus usually up to one check interval of output (more when a request drops a pending pause), and every other session, including one whose throttle stopped after a failed pause (a failed resume kills FFmpeg), writes the rest of the file, so output can still exhaust storage later. Each session has an `igloo-hls-<number>` directory under the stored transcode directory, on which the running server holds an advisory lock (`flock`) until it removes the directory. The kernel drops the lock when the server dies, so startup removes the directories a crash left and keeps those of another server's live streams. Servers on one host can therefore share a transcode directory on a local disk, or on a network share through the same Linux mount (checked with two servers on Linux; macOS takes the same lock on a local disk, which has not been run on a Mac). Servers on different hosts cannot, since a network filesystem may not carry a directory lock between them. A filesystem without directory locks, such as an NFS or SMB volume mounted on macOS, plays as well, but startup removes every session directory on it, a live one of another server too; the same goes for a security policy that denies the lock. A directory whose lock fails for another reason stays, with a warning, and a session that cannot take its lock does not start. Startup cleans only the directory Settings names now. A stream that began before a move stays in the old one, so a crash during it leaves its directory there; delete that `igloo-hls-<number>` directory by hand.

### Run-ahead throttling

[`hls_throttle.go`](../server/cmd/api/hls_throttle.go) keeps FFmpeg from running far ahead of its clients. Each running personal transcode is checked every throttle interval. The check reads FFmpeg's live playlist, sums its `#EXTINF` durations, and measures how much output lies past the end of the furthest segment any client has requested. Before the first segment request, that is the session start. When a check finds the output at or past the pause mark, and FFmpeg has not finalized its playlist (it is exiting then), the server sends FFmpeg `SIGSTOP`, so a pause usually lands within one interval of output beyond it; once a client gets within the resume mark, it sends `SIGCONT`. Both marks are in the [settings table](#operational-settings-and-budgets). Requests only ever move the furthest point forward, so a rewind never pauses FFmpeg early. Only personal transcodes are throttled; other sessions run to the end of the file as before. A watch room never rebases a seek into a new session, so a far seek there needs output FFmpeg has already written. A copy-video session serves FFmpeg's live `EVENT` playlist, and Media3 marks a live playlist that stops growing as stuck (after 3.5 target durations): a seek past its end before the next reload after a resume would fail TV playback, so remuxes are not paused.

When FFmpeg pauses, the periodic worker caches the total duration and the end time of each written segment by index. A segment request checks that snapshot before waiting for its file, without reading or parsing the playlist. It resumes FFmpeg immediately if less than the resume mark remains beyond the furthest request or if that segment is missing from the snapshot. Exactly at the mark, FFmpeg stays paused. The worker refreshes the snapshot while paused and resumes FFmpeg if the playlist becomes unreadable or finalized. Only the worker can pause FFmpeg. When a signal fails, or the process is gone, the session stops being throttled; a failed resume of a live process also kills it, so clients see a failed session they recover from rather than a frozen one.

The resume mark matches the forward rebase threshold the web and TV clients share. They rebase any seek more than 120 s past the settled playhead into a new session, and the segments they request are never behind that playhead, so a single seek they keep inside the session from steady playback lands on or within a segment or two of output that already exists (apart from a session's first seconds), and FFmpeg is already running when it does not. A quick chain of forward seeks can still pass the output, since each is measured from the playhead the previous one settled on; that request resumes FFmpeg and waits for it, at the catch-up rate below, where an unthrottled FFmpeg was often already there. An encoder slower than real time loses its lead during playback either way, but it no longer builds one while a player sits paused, so a seek after a long pause can now meet the segment wait and its `503` where it used to find output written. After a resume, FFmpeg's `-readrate` detects the lag and catches up at 1.05 × the read rate (`-readrate_catchup`, FFmpeg 8.0 and later) rather than at full speed; an older external FFmpeg bursts at full speed until it reaches the pause mark again. Throttling is on by default, and `HLS_THROTTLE=false` turns it off at startup. With it off, sessions run to the end of the file as before. A process stopped when the server dies abruptly is not normally left frozen: Linux kills it with the parent-death signal, and on macOS its orphaned process group receives `SIGHUP` and `SIGCONT`, and FFmpeg, which installs no `SIGHUP` handler, normally exits (a server started with `SIGHUP` ignored passes that on, and FFmpeg then runs to the end of the file). Jellyfin has an equivalent throttler, off by default, that pauses and resumes FFmpeg through stdin keys (one of them added by its patched build); Igloo runs FFmpeg with `-nostdin`, and signals work with any build.

### Refresh, failure, and stop

Manifest and asset requests refresh the idle TTL. A personal manifest with `keepalive=1` refreshes an existing healthy session and returns its playlist, but never creates one; a missing or failed session returns `404`. An ordinary manifest replaces a failed FFmpeg session. Assets never create sessions and can still serve completed output from a failed process. Client retry budgets must bound repeated failures at the same source position.

`POST /api/movies/{id}/hls/session/stop?playback_session=<uuid>` (or the episode equivalent) stops that owner's cached sessions for this media and UUID. It returns success even when none exist. **An in-flight creation can publish after stop and remain until idle expiry**; stop is not a cancellation barrier. Allocate a fresh UUID for each independent playback instance so a late stop cannot target a newly opened player.

Room sessions use `room:<id>`, always start at zero, and warm up at room creation. Any member's requests refresh them; a later manifest recreates an expired or failed session from zero. Room deletion invalidates authorization caches, blocks late session publication with a tombstone, tears down output, and closes room WebSockets. Scanner deletion of the movie performs equivalent teardown after commit. Ordinary technical rescans invalidate output without deleting rooms. Deleting a user stops that user's personal sessions and tears down the rooms they own, as room deletion does. A member removed by the owner (`PUT /api/watch-rooms/{id}/members`), or who leaves (`POST /api/watch-rooms/{id}/leave`), loses cached authorization at once; the room session keeps running for the others.

**Web client:** each player mount generates a fresh UUID without persistent storage. While HLS is ready and the player is rendered, a timer uses the keepalive interval in the settings table. Personal pings are refresh-only; room pings are ordinary manifests. The timer pauses during capacity recovery, skips overlapping pings, discards response bodies, and aborts on unmount. Room recovery reloads the stream and reapplies the latest room position/play state after loading.

**Web client, room presses:** the page tells the room of a Play once the video starts, so a Play that still waits for data outlasts a paused room's state, but not another member's newer Pause. The page's commands carry a `command_id`, and the room's answer to the viewer's last one is recognised by it. The room's state carries `changed_at`, the time of its last command; it has none until the first command since the room was empty. After a reconnect the page compares it with the last one it received. If it is the same, a press the room had not answered was lost: it is sent again from where the viewer then is, a seek still waiting to be sent included, unless it is older than the resend limit in the settings table, another member's command came after it, or it is a Pause that a waiting Play took back. A waiting Play goes on waiting. If it is another one, the room has changed and its state wins. Presses made while reconnecting move only this player, and the room's state wins after. The server forgets a room when its last viewer's connection closes, also in a server restart: `changed_at` is then missing, and a viewer who comes back alone puts back what their player has, also while their video still loads. After a room command, a playing viewer whose video took longer to load than the drift threshold is moved on to the room's position for as long as each load leaves a smaller gap than the last, then plays from there, so a slow link lags instead of seeking for ever. A press counts from the picture its viewer sees, on every control and on IglooTV: a viewer who lags and pauses takes the others back to that picture, so that nobody misses a part. Only a viewer who waits for a copied stream to grow counts from the room's position ([Timeline, seeking, and resume](#timeline-seeking-and-resume)). A playing room's clock stops at the film's stored length. A player that is told to go to within the end tolerance in the settings table of its own video's end goes to that end and stays there, paused, so the next Play starts the film over. Play and pause made on the video element itself (a browser menu, a picture-in-picture window without the page's media-session actions) stay with that viewer.

### Shutdown and process ownership

Shutdown first prevents HLS starts/publication, cancels subtitle work, empties the HLS cache, and stops sessions concurrently. Waiting requests see the lost-session or unavailable responses described [below](#http-responses). HTTP connections then receive the grace period in the settings table, after which remaining streams are closed. Main waits for teardown rather than exiting when the listener closes.

Playback, subtitle, cover and seek-measurement children have separate process groups; startup and metadata probes share the server's. Linux adds a parent-death `SIGKILL` to all of them; macOS has no equivalent here, so an abrupt server death can leave FFmpeg running until it finishes or fails, usually when the next start removes its session directory (a throttled FFmpeg stopped at that moment normally exits on the `SIGHUP` its orphaned process group receives). Stopping a session kills FFmpeg with `SIGKILL`, which also ends a process the throttle has stopped. Embedded-binary cleanup follows the [binary strategy](#binary-strategy).

## HLS output and video processing

[`ffmpeg_hls.go`](../server/cmd/internal/ffmpeg/ffmpeg_hls.go) centralizes arguments. HLS uses fragmented MP4 with `init.mp4`, `segment_N.m4s` starting at zero, and `playlist.m3u8`. The muxer receives `-f hls -hls_segment_type fmp4 -hls_playlist_type event -hls_list_size 0`, `movflags=+frag_discont` as segment options, absolute output paths, and the segment target in the [settings table](#operational-settings-and-budgets). `temp_file` and, when applicable, `independent_segments` are combined in one `-hls_flags` value.

| Session state | Served playlist |
| --- | --- |
| Running video transcode | Synthesized VOD playlist for the remaining duration, allowing requests anywhere in the window before all output exists |
| Running copy-video | FFmpeg's EVENT playlist with rewritten asset URLs and `#EXT-X-START:TIME-OFFSET=0`; only produced segments are listed |
| Exited process with playable output | Finalized FFmpeg playlist, converted to VOD with `#EXT-X-ENDLIST`, even after a failed exit except for failed audio compensation |

The synthesized count uses the last video frame predicted by `HLSSegmentCount`, not simply `ceil(duration / segment time)`. It uses the lower available nominal/average rate, or the fallback rate in the settings table. Segment declarations use the target duration except for the final remainder. This prediction can differ from unusual source timing; the [past-end response](#http-responses) distinguishes a nonexistent trailing segment from a lost session. A finalized playlist without playable segments is not served as a successful complete asset.

Only transcodes whose encoder is considered capable of forced IDRs advertise `#EXT-X-INDEPENDENT-SEGMENTS`. `HLSSegmentsAreIndependent` controls both FFmpeg and synthesized playlists. CPU, VideoToolbox, NVENC and QSV paths qualify; NVENC and QSV because they always receive their forced-IDR options. Copy-video never qualifies, for the sampling limitation described under [remux fallback](#profiles-and-remux-fallback).

Video transcodes use H.264 High profile, the selected bitrate/maxrate/buffer, aspect-preserving scaling to the target height with width `-2`, and BT.709 output color tags. CPU encoding uses `libx264 -preset veryfast -sc_threshold:v:0 0`. Known frame rate supplies `-g:v:0` and `-keyint_min:v:0` as the ceiling of frame rate times segment target; every encoder also receives `-force_key_frames:0 expr:gte(t,n_forced*4)`. Frame timestamps still determine actual muxed boundaries.

Common arguments are `-nostdin -nostats -y -fflags +genpts`, bounded input analysis (`-analyzeduration 5000000 -probesize 5000000`), metadata/chapter removal, `-avoid_negative_ts make_zero`, and `-max_muxing_queue_size 1024`. Read-rate options are always included, with values in the settings table. The read rate bounds speed, and [throttling](#run-ahead-throttling) bounds how far ahead FFmpeg runs. No per-process `-threads` limit is set.

Interlaced video prepends software `yadif` in its default frame-preserving mode before scaling. Rotation relies on FFmpeg autorotation during transcode; copy paths leave source rotation metadata intact. A difference above the configured tolerance between nominal and average frame rates is logged as VFR; no `fps` filter is applied.

For SDR tagged `smpte170m`/`bt470bg`, or untagged sources narrower than 1280 and no taller than 576, the software scale converts the BT.601 matrix to BT.709. CUDA/QSV scaling paths perform that conversion before upload. This converts the matrix, not color primaries. Merely setting BT.709 metadata is not a pixel conversion.

## Hardware acceleration and HDR

The stored device setting and effective device can differ. [`capabilities.go`](../server/cmd/internal/ffmpeg/capabilities.go) resolves unsupported or unusable selections to CPU before encoding. `/api/settings/playback` reports the configured/effective devices, fallback reason, and height cap. FFmpeg's own error, which can name local paths, is part of the reason only for an administrator. Drivers, device access, and source decoding still affect runtime success.

| Device | Decode request | Video encoder and checks | Scaling/filter path |
| --- | --- | --- | --- |
| `cpu` | Software | `libx264` | Software |
| `apple` | `-hwaccel videotoolbox` | `h264_videotoolbox` must be listed; no general encode runtime probe | Software SDR; progressive HDR can use runtime-probed `scale_vt` |
| `nvidia` | `-hwaccel cuda` when listed | `h264_nvenc` must pass a runtime encode probe | Software unless CUDA scale/tone-map chains also pass their probes |
| `intel` | Software; no QSV decode flag | `h264_qsv` must pass a runtime encode probe | Software, or runtime-probed `scale_qsv` for SDR |

NVENC receives `-rc vbr -preset p4 -forced-idr 1`. QSV receives `-preset veryfast -look_ahead 1 -forced_idr 1`. Device/filter probes use synthetic frames, not an exhaustive source-codec test. No path sets `-hwaccel_output_format`; filter chains operate on system-memory frames or explicitly upload them.

The software SDR chain is `scale=-2:<height>,format=<pixel format>,setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709`. The pixel format is `nv12` for Intel and `yuv420p` otherwise. CUDA SDR uses `format=nv12,setparams=...,hwupload,scale_cuda=w=-2:h=<height>:format=yuv420p`; QSV SDR uses `format=nv12,hwupload=extra_hw_frames=64,scale_qsv=w=-2:h=<height>:format=nv12`. Hardware upload chains initialize a named filter device. The output `-pix_fmt yuv420p` is omitted for QSV and CUDA/VideoToolbox hardware-frame chains, which choose format in the filter graph.

HDR detection uses stored `color_transfer`: `smpte2084` (PQ) or `arib-std-b67` (HLG). Copy-video does not tone-map: a copied HEVC HDR stream stays HDR (see [remux fallback](#profiles-and-remux-fallback)). Transcoding HDR to the SDR profiles normally uses:

```text
zscale=w=-2:h=<height>:t=linear:npl=100,format=gbrpf32le,
zscale=p=bt709,tonemap=tonemap=hable:desat=0,
zscale=t=bt709:m=bt709:r=tv,format=<pixel format>,
setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709
```

With usable CUDA filters and successful scale and tone-map probes, NVIDIA instead uses:

```text
format=p010le,hwupload,scale_cuda=w=-2:h=<height>:format=p010,
tonemap_cuda=format=yuv420p:p=bt709:t=bt709:m=bt709:tonemap=hable:desat=0
```

Progressive Apple HDR can use the runtime-probed chain:

```text
format=p010le,hwupload,
scale_vt=w=-2:h=<height>:color_matrix=bt709:color_primaries=bt709:color_transfer=bt709
```

Interlaced Apple HDR uses software tone mapping because the probe covers only the progressive chain. Intel HDR also stays on software filters. A failed hardware filter probe can retain hardware encoding with software filtering; it does not necessarily select CPU encoding. Tone-map tuning is not user-configurable.

## Timeline, seeking, and resume

Keep three values separate:

| Value | Meaning and use |
| --- | --- |
| Requested `start` | Nonnegative integer source offset supplied by the client |
| Effective normalized start | Server clamps a request at/past duration to the tail offset in the settings table, or zero for shorter media; used for the session key, FFmpeg input seek, and rewritten asset URLs |
| Advisory actual start | `X-Igloo-Actual-Start`, when known; used to map local media time and subtitle timing back to source time, not to replace the session URL key |

For positive starts, `-ss` precedes `-i`. Transcode planning reports the effective start as actual; copy-video may begin at an earlier source keyframe. Copy-video sessions add `-noaccurate_seek`, so audio they encode starts at that same keyframe instead of being trimmed to the target: an accurately seeked audio stream began up to a GOP after the copied video, and when that gap outlasted the first segment (a Matroska seek that lands a whole cue early, as described below, makes it long), the fMP4 muxer wrote `init.mp4` before any E-AC-3 packet was parsed, without `dec3` or `mvex`, which Media3 cannot play. Timestamps, and so A/V sync, are unchanged. A source whose own audio track starts more than a segment after its video had the same problem at any start, so explicit E-AC-3/AC-3 audio is padded with silence back to output time zero, where the video starts at zero or after an accurate seek; the source's audio delay is kept. A copy-video session past zero starts its video at the keyframe the seek lands on, below zero, where `first_pts=0` would trim audio the video needs. Its audio normally starts with that keyframe and keeps the plain filter, which neither trims it nor rewrites its timestamps. Only a source whose audio begins later can leave the first segment without a Dolby packet, so a copy-video session past zero with explicit audio measures, before FFmpeg starts, where both its video and its audio begin after the seek: the measurement described below, which also lists the audio stream's first packet.

For these resumes, audio more than 3 s after the keyframe's decode time qualifies for padding if it needs at most 18 s of silence. The silence starts at the earlier of the keyframe's display time and the effective normalized start. Igloo sets `first_pts` to the landing minus that normalized start, in samples, capped at zero. `first_pts` counts samples at its filter's input rate, so this pad runs in a second `aresample` after the first has brought the source to the 48 kHz output rate. Zero starts and transcodes use the same 18 s limit from the effective start. Longer delays and unavailable timestamps use the plain filter.

For a copy-video seek or a zero start, FFmpeg copies the selected streams into a single `framecrc` listing with immediate packet flushing and a 1 µs interleave limit. For a positive transcode seek, a copied audio packet before the target can be discarded entirely. Igloo instead repeats the accurate input seek, decodes the selected audio to 48 kHz PCM and reads the first surviving frame's timestamp with `-stats_enc_pre`. A separate video `framecrc` output lets the server follow video progress even while waiting for that frame. A fallback past zero gets its own accurate measurement even when the remux measurement succeeded. At zero, fallback reuses a successful measurement. A failed measurement gets one fresh attempt on fallback. Neither a padded remux retry nor a permit wait repeats a measurement.

Igloo reads the timestamps incrementally, stops FFmpeg and waits for exit once it sees both timestamps or video decode time passes the effective start by 18 s. This bounds the useful timeline inspected, not bytes read during probing or demuxer read-ahead. If no audio appears, the video landing still supplies the header. Each measurement has a five-second deadline. On measurement failure or timeout, Igloo starts unpadded and measures video alone alongside a copy-video resume. Cancellation, a superseding seek or shutdown stops the measurement.

The muxer closes the first segment by decode time, which a stream with B-frames reaches its reorder delay ahead of display time: 83 ms with two B-frames at 24 fps, but 2 s at 1 fps. The cutoff is a heuristic: it takes the keyframe that closes the segment to be decoded as far ahead of its display time as the landing keyframe is, which variable-frame-rate video need not honour. If an unpadded resume produces invalid Dolby initialization, Igloo tries the remux once more with padding when the measured audio starts after the padding origin and fits the silence limit. This also applies with a cached safe video verdict. Each attempt has its own preflight budget. An unavailable measurement or a failed retry leads to validated transcode fallback. On ordinary sources unpadded audio is muxed in time when it begins less than a segment after the keyframe's decode time (measured at 24 fps: 3.8 s after the keyframe's display time works and 3.95 s does not), or later where keyframes are further apart than a segment and the first segment closes later. Explicit Dolby sets `-max_interleave_delta 18000000` (18 s). This keeps video queued until delayed audio can supply silence. The queue holds compressed packets, so its memory cost depends on bitrate. The previous 10 s window produced invalid initialization with a 4 s GOP and a 14 s delay. The pinned build now passes delays through 18 s in that fixture. Output timestamps are normalized toward zero. Do not interpret the header as a measurement of the first decoded audio/video sample under every source timing condition.

A copy-video session's actual start is measured, not predicted from a seek index, because FFmpeg's input seek does not simply take the last keyframe at or before `start`. For Matroska video with B-frames it aims 3/23 s (about 0.13 s) early, so a start just past a cue lands on the cue before it, a whole GOP or cue gap back: Captain Marvel at `start=1790` begins at 1780.195, not at its 1789.997 keyframe. MP4 picks keyframes by decode time, which can land a few frames after `start`. For each copy-video session past zero, [`SeekLanding`](../server/cmd/internal/ffmpeg/ffmpeg_seek_landing.go) (`SeekLandingWithAudio` for a session with explicit audio) runs the same FFmpeg with the session's probe and seek options and reads the first copied video packet with `-copyts -start_at_zero`. These flags preserve the packet's offset from the container start, normalizing the timestamp origin to the playback timeline rather than reporting the raw packet timestamp. For example, a container starting at PTS 5 with `start=12` and a landing at packet PTS 15 reports an actual start of 10 seconds, keeping progress and subtitles on that timeline. A landing after `start` is reported as `start`, so the header never exceeds it; the web client discards a larger value. The header is the first copied video packet's time. Matroska clusters begin at keyframes, so the session's first audio packet starts with or just after it (0 to 27 ms on library files); MP4 interleaves audio ahead of the keyframe, and the first audio packet can precede it by up to about 0.1 s (45 to 97 ms measured), which the header does not include. Starts at zero and transcodes always report the exact start regardless of the audio measurement. A session with explicit audio is measured before FFmpeg starts, as above, and is created knowing its start. Any other, and one whose first measurement failed or timed out, is measured alongside FFmpeg: the first manifest response waits for the measurement up to the bound in the [settings table](#operational-settings-and-budgets), though it has normally finished before the first segment. A failed measurement, or one that outlasts that wait, leaves the header off; a later manifest carries it once known. The measurement ends with its session.

A client maps absolute position as session-local time plus the actual start when available, otherwise the effective normalized start. Supply that same offset as the subtitle endpoint's optional numeric `start`; subtitle offsets can be fractional even though HLS request starts are whole seconds. Direct playback normally omits subtitle `start`. [Subtitle handling](#subtitles) defines the different cue/packet trimming behavior.

**Web client:** resume clamps its absolute target to known duration and applies the HLS rewind in the settings table before creating the window. Direct initialization uses the clamped target without HLS rebasing. The hls.js player starts loading only once the first manifest has been parsed (`autoStartLoad: false`) and places its start at the target less the measured actual start, so the correction never rebuilds the player or refetches the first segment; without the header it starts at the requested window start's offset. Native HLS (iPhone Safari) applies the correction with a seek. These are player policies; the server neither reads saved progress to choose HLS `start` nor applies the web rewind itself.

The web player rebases when seeking before its current window or sufficiently far ahead of the settled playhead, using the threshold and settling delay in the settings table. Element seek events cover native/fullscreen/PiP controls as well as page controls. Page and element seeks settle as one run, so the viewer's latest input wins. A `seeking` event arrives after the write that caused it, so the player ignores one that reads the position of a seek older than the viewer's latest, or of the player's or hls.js's own move (the start position, a stall nudge, a jump over a buffer gap that hls.js reports), allowing for WebKit clamping that position to the seekable end before the event; any other element seek replaces a held page seek, however short. A page seek the session cannot serve leaves the element in place until the run settles; a stream reload before then (a capacity retry or a lost session's recovery) rebases it at once instead of dropping it, and a mode fallback opens at it. Such a target is shown but not saved as progress, since nothing played there. Any seek made while the page is already changing the stream, with the page's or the browser's controls and however short, replaces the change; the old window's earlier seeks, hls.js's own moves and a Play that restarts an ended element do not. When the old window plays to its end while a seek is about to leave it, that end does not count as the title's: it saves no progress, Up Next stays closed and the next window plays on. Any other end counts, and a stream that a recovery is still opening then stays paused, keeps the completion as the saved progress until the viewer seeks, and starts the title over on Play. The player converts the element's session-relative clock with the measured actual start, so the rest of the page works in absolute source time. Each rebase to another window requests its manifest. Watch rooms do not use personal rebasing. A room's session starts at zero, so a session made again under a room that is far into the film takes minutes to get back to it at the copy's read rate. A web member playing through hls.js, whose copied stream ends before the room, therefore waits at its end and follows it as it grows, playing only once it reaches the room. Until then their Play, Pause and skips count from the room's position, so waiting never moves the others. A skip forward goes past it: the page knows only the end of the stream, not the film's, so the server's limit, the film's stored length, is the only one. The page says that it is catching up and shows the room's play state and position in its controls ([design system](design-system.md#35-playback-surfaces)). In a window that starts past 0, Play after the end counts as a seek to 0 when Play returns the element to the start of its window, because the title begins before that.

Movie trailer pre-roll is another **web-client** policy: the account preference and `/preroll` queue select YouTube embeds, without server video download/proxying. The movie player mounts during the final trailer's warm-up interval, on skip, or when no usable queue exists. Episodes, rooms, resumed playback, and `autoplay=true` skip pre-roll; the decision is made once at page entry. Progress is not saved during trailers.

## Readiness, HTTP responses, and recovery

### Server readiness

Segments are written as `.tmp` and renamed on completion (`temp_file`). Only nonempty final names are served; temporary names are invalid asset requests. Initialization has no temporary rename: nonempty `init.mp4` is ready when the first segment's temporary/final name exists or the process has exited.

A running transcode manifest waits for ready initialization; a running copy-video manifest waits for a published segment and then, past zero, for an [actual-start measurement](#timeline-seeking-and-resume) still running alongside it, up to its bound. A player told to start past the end of a live playlist starts at that end, seconds before the position. The web player therefore sends `play_offset`, how far past `start` it plays from (none for a play from the title's beginning), and a manifest also waits until the output reaches that position with its longest segment to spare. The position counts from the actual start, so the manifest waits for a measurement that outlasts its own bound too. Once the session is older than the readiness budget, it is answered with what there is, so a playing client's reload does not wait. Manifest, preflight, capacity, segment wait, and polling budgets are collected in the [settings table](#operational-settings-and-budgets). A cold personal remux request can traverse all three startup budgets and a padded retry can add one more preflight, after the audio measurement for an explicit profile. Dolby initialization shares the remux preflight or transcode first-output budget; cancellation of a shared creator can add further attempts. Configure client timeouts accordingly. Request cancellation ends readiness polling and a personal remux preflight; a watch room's preflight serves every member, so only shutdown, which stops any preflight, ends it early. A stopped preflight stops its FFmpeg, starts no fallback, and stores no verdict, even when its client leaves just as the sample is ready.

Ready files are opened and statted before `http.ServeContent`, pinning the descriptor across cleanup. Unexpected open/stat failures are logged internally and sanitized for clients; a known stopped session is classified as lost instead. The router restores `io.ReaderFrom` through session middleware so file serving can use the transport's optimized copy path where supported.

### HTTP responses

This table explains playback decisions; [OpenAPI](openapi.json) remains the exhaustive per-endpoint contract.

| Response | Meaning and client responsibility |
| --- | --- |
| Manifest `200` | HLS media playlist (`application/vnd.apple.mpegurl`); follow its URLs and inspect diagnostic headers as needed |
| Asset/direct `200` or `206` | Complete file or byte range; multiple ranges use `multipart/byteranges`; HLS assets use `video/mp4`, direct files their media MIME type |
| `304` | Bodyless conditional response, not a JSON envelope |
| `412` | Bodyless failed `If-Match` or applicable `If-Unmodified-Since` precondition |
| `416` | Go `ServeContent` plain-text malformed/unsatisfiable range error; `Content-Range` is present when applicable |
| `400` | Invalid parameters or track selection; fix the request rather than blindly retrying |
| `401` / room `403` | Authentication / room authorization failure |
| Room `409` | Pinned track drift on routes that check it; recreate the room with current tracks |
| Manifest `404` | Missing media, no playable output, stopped/replaced session during a wait, or refresh-only session loss; inspect context before retrying |
| Asset `404` without marker | Missing/lost session; request a manifest for the desired position |
| Asset `404` with `X-Igloo-Segment: past-end` | A cleanly exited process did not write that file; treat it as end of available media, not session loss |
| `422` | Unusable stored media/audio metadata; repeated unchanged requests will not repair it |
| HLS `500` | Unexpected preparation/I/O/FFmpeg error or unavailable explicit audio encoder; detailed causes stay in logs. A missing asset after a failed encode can be recovered by requesting an ordinary manifest, which replaces the session |
| HLS `503` | Capacity/storage/shutdown or output not ready; honor `Retry-After` and bound retries |
| Subtitle `415` | Codec/container unsupported by that subtitle endpoint |
| Subtitle-stream `503` | Stream slots exhausted or shutdown; honor its `Retry-After` |

Application errors before streaming normally use the JSON error envelope. A media file that is gone (`404`) or an AIFF track with no WAV form (`415`) is logged as a warning, any other failure to open or read it before the response starts as an error. Failures after response bytes have started cannot switch to a JSON status; [Matroska streams](#matroska-streams) deliberately terminate incomplete responses on FFmpeg failure.

Direct files emit a strong ETag derived from size and nanosecond mtime plus Last-Modified. Ready HLS assets emit Last-Modified but **no ETag**. Matching `If-None-Match` (including `*`) or applicable `If-Modified-Since` can return `304`; `If-Match` with a specific tag cannot match an HLS asset. `If-Range` validates a range or causes a full `200` when it does not match; HLS supports date validators, while direct files also support their ETag. Do not assume every non-200 response has JSON.

HLS manifest, asset, and stop handlers set `Cache-Control: no-store`, including handler errors. A playlist of 1,400 bytes or more is sent gzip-compressed to a client whose `Accept-Encoding` accepts it, since a running copy-video session re-sends its growing playlist on every reload; segments and `init.mp4` are never compressed, which keeps them on the sendfile path. Authentication/session middleware can answer before that header is set, and Go's range-error response strips it. Successful subtitle streams also use `no-store`. Retry delays by cause are listed once in the [settings table](#operational-settings-and-budgets).

### Web-client recovery policies

The web player prefers hls.js when classic MediaSource supports its fMP4 baseline; native HLS is the fallback (`web/src/lib/browser-capabilities.ts`). These implementations expose different errors, so the following policies are not universal server guarantees:

- Fatal manifest `503` enters capacity retry, retaining the waiting notice until a manifest loads. The retry opens the stream where the viewer is by then, or where a seek under way ends, so it can open another window. Keepalive pauses during this state.
- hls.js does not internally retry `503`, or segment `500`; application recovery owns them. Manifest/level `500` and other server/proxy failures retain hls.js retry behavior.
- Plain segment `404`, fatal segment `500`, or refresh-only `404` requests a personal rebase at the playhead (the refresh-only one where the viewer is or a seek under way ends). An instance with no buffered media reports its intended start rather than a reset element time; a seek made since then counts instead. A marked past-end `404` stops loading and signals end of stream; a subsequent seek rearms loading.
- Segment-not-ready `503` and no-answer/status-zero failures have separate bounded load retries. Buffered fragments reset those consecutive-failure budgets and one-shot media-error recovery.
- The lost-session retry budget belongs to the media item and survives window replacement; it resets after the incident interval, and when a fallback switches the playback mode. A waiting retry is dropped once another source opens. One that waits out its spacing reloads where the viewer is by then, or where a seek under way ends, not where the loss was reported, and a rebase made meanwhile replaces it and spends its attempt, reloading the stream even when the window stays the same. Until the next window's URL has rendered, the seek bar shows where it opens, while the old window's playhead is still what is saved as progress. By then a source whose session is lost takes no mode fallback and starts no capacity retry. A recovery, also one that waits out its spacing, replaces a capacity retry. A loss the old window reports by then is answered by the next one, unless the viewer has sought again since: that seek replaces the change at once, and reloads the stream when it comes back to the old window's start. A loss spends one attempt, however many seeks replace its recovery. Opening a different media item remounts the player.
- Native HLS gets manifest preflight handling but lacks the hls.js segment-status handlers. A native `MEDIA_ERR_NETWORK` invokes bounded lost-session recovery; a real network outage can exhaust it.
- A failure no recovery took ends on the error screen, which cancels any retry still waiting. One of a stream already being replaced is held while the browser is online, and shown only if the next stream does not come. Its **Try again** restarts in the same mode at the last known position. That is the latest of: a seek target (a held one included), a start the page asked for (Resume, a rebase, a lost-session reload) or a source applied, and a time a source reported after leaving the start of its own clock. A source sitting at that start reads the same after a load, a reset or an hls.js media recovery as after playing there, so such a reading is not used; nor are the old window's reports while a rebase is still changing the URL. The position is written to the URL `start` before the player remounts, so one new window opens. With no position known, the URL `start` stands. It also stands, or the start a waiting lost-session reload brought ahead of it, for a press made offline, where the URL change would wait on the session check, and for one whose session check fails without a `401` (the server unreachable), where the change would end on the app's error screen; the position is kept for the next press unless the reopened stream starts first. A `401` still makes the change, so the guard signs the viewer out.

The exact web budgets and timeouts are in the [settings table](#operational-settings-and-budgets). Room reload/re-synchronization is described under [session lifecycle](#session-lifecycle).

## Subtitles

Movie and episode subtitle endpoints use the ordinal and authentication rules under [media requests](#media-identity-and-requests) and [audio selection](#audio-selection-and-encoding). They are independent of HLS sessions; clients choose the offset using the [timeline rules](#timeline-seeking-and-resume). Igloo does not burn these subtitles into HLS video.

### WebVTT

`/subtitles/{trackIndex}/web.vtt` converts the selected stream and returns `text/vtt`:

```text
ffmpeg -v error -i <source> -map 0:<absolute stream index> -c:s webvtt -f webvtt pipe:1
```

The early bitmap rejection list is PGS (`hdmv_pgs_subtitle`), DVD (`dvd_subtitle`), DVB (`dvb_subtitle`), and XSUB (`xsub`), returning `415`. So do the text codecs Igloo's FFmpeg has no decoder for: `hdmv_text_subtitle`, `dvb_teletext`, and `arib_caption`. A run could only fail on those, so the server answers without starting one. This is not exhaustive classification of every unsupported subtitle codec: other unconvertible codecs can reach FFmpeg and fail with `500`. Escaped `\h` sequences in successful output become spaces.

Igloo's FFmpeg writes a `<` or `>` of cue text as `&lt;` or `&gt;`, whatever format the text comes from, so the only tags in its WebVTT are the `<i>`, `<b>` and `<u>` it writes itself. It leaves out an empty line, which would end the cue: a SubRip cue with a blank line in it goes on after that line. Its SubRip decoder keeps words in angle brackets as text (`I <3 you > all`, `x <y> z`, `<yes/no>`):

- **A start tag is text** when it has no attribute with a value, is not a bare name closed with `/` (`<note/>`, `<note />`), no end tag of its name follows within 1,024 bytes, and it is neither `<i>`, `<b>`, `<u>`, `<s>`, `<font>` or `<br>` nor an HTML element whose end tag may be left out, such as `<p>`.
- **These need their end tag too:** `<b and c>`, `< b >`, `< i>` except at the start of a line, `<c>`, and a letter with a class, as in `<c.h>` or `<b.txt>`, unless its classes are colors WebVTT itself defines (`<c.yellow>`, `<c.bg_blue>`).
- **A voice or language tag without its end tag is text** right after a letter or digit (`x<v for low, x>v`), when it names no speaker or language (`<lang.en>`), and when an operator (made of `&`, `|`, `=`, `+`, `*` or `/`) and a blank follow its name (`a <v && b > d`).
- **An end tag** of `<b>`, `<i>`, `<s>` or `<u>` can have blanks around its letter and slash, as text recognition writes it (`< /i >`).
- **Dropped, with the text they mark kept:** WebVTT's own tags, which a SubRip file made from WebVTT can carry (`<c.yellow>`, `<v Bob>`, `<lang en>`, `<ruby>`, `<rt>` and word timestamps), comments, the markers of Word's HTML (`<?xml …>`, `<![if …]>`) and the class of `<b.loud>…</b>`.
- **Markup written loosely stays visible as text:** a tag with any other class that its cue does not close (except `<ruby.x>` and `<rt.x>`), one with a `<` inside it, even in a speaker's name, and one with 128 bytes or more between its brackets.
- **SAMI is HTML**, so there an unknown tag is always a tag (`<o:p>`), if its name starts with a letter or digit.

An upstream FFmpeg, which `IGLOO_FFMPEG_PATH` can name in development, writes cue text unescaped, and WebVTT kept from a run with it stays so. Each response therefore sends a `<` in cue text as `&lt;` unless it begins WebVTT markup that its cue closes. That leaves the output of Igloo's FFmpeg as it is, and escapes nothing twice. Such markup is a tag that starts with a timestamp whose minutes and seconds are under 60, or a start or end tag named `c`, `i`, `b`, `u`, `v`, `lang`, `ruby` or `rt`. An end tag with more than its name in it (`</c.yellow>`, `</i >`) is left too: a browser drops it as a tag it does not know, and such a tag is far more often markup written loosely than text meant to be seen. As in a browser, a start tag's classes and annotation, or whatever follows the timestamp, run to the next `>` in the cue, over line ends and any `<` on the way. A browser would read any other `<` as the start of a tag and hide the text up to the next `>`, or to the end of the cue. The upstream SubRip decoder passes on a tag with a class, a voice tag and a word timestamp as text, which browsers have always read as the markup they are, so those stay. `&` is sent as it is, by FFmpeg too: many WebVTT files hold references escaped twice (`D&amp;amp;D`), which a browser shows as `D&D` only this way. The in-memory entry and the kept file hold FFmpeg's output, not the escaped form. Cues of 1,400 bytes or more are sent gzip-compressed to a client whose `Accept-Encoding` accepts it; the Matroska subtitle stream is never compressed.

Full, unshifted output is cached by media kind, physical file ID, and absolute stream index. Concurrent requests share an extraction detached from the first request, so a departing caller stops waiting without canceling others' work, and a request sent again while it runs joins it rather than reading the file from the start. Shutdown or a budget running out cancels it; a read of kept WebVTT stalled in the filesystem is then abandoned, not stopped, and after a budget ran out the next request starts its own. Cache hits renew its idle lifetime, except for WebVTT that may be missing cues: from a run FFmpeg logged an error in, whether a direct read or one kept as WebVTT, or converted from a copy set aside (below). That entry still answers the requests of the next hour, and expires an hour after it was made however often it is hit, so a failure that passes is not served on while anyone watches, and a file that is itself damaged is read again at most once an hour; the requests that find the entry expired wait on that read. The expired entry is kept for another hour, asked for or not, and for as long as a read of it runs. A read that fails then, or times out, answers them with the entry's WebVTT, logs one warning, and serves that WebVTT for another hour before the next read, as long as no invalidation, of any file, or other read of the track came meanwhile, even one whose WebVTT has expired since: failing every request until a read works would only repeat the read. If another read of the track answered meanwhile, the failed read answers with that read's WebVTT while it is still served. Invalidation advances a generation captured before source metadata resolution; extraction deduplication includes that generation and, for a track a WebVTT request may copy, the copy's identity (cache directory and its generation, source path, the source's identity as in the copy's name, and the copy's form: codec plan or kept WebVTT) and whether the track cache admits the request, and cache publication and renewal are synchronized with invalidation. Older requests can finish with their original cues but cannot repopulate or renew the cache. The entry is keyed by file and stream, not by the source's identity: between a file's replacement and the scanner's invalidation of it, the entry holds the cues of whichever read finished last, of the old file or the new. Track copies are invalidated before the WebVTT generation advances, so new work cannot convert an invalidated copy. Eviction remains specific to the physical file and media kind; see the [settings table](#operational-settings-and-budgets).

A cache miss converts the track's [cached copy](#subtitle-track-cache) rather than the media file. The command above then takes the Matroska copy as input: the server probes the source container's start time, preserves the copy's timestamps with `-copyts`, and subtracts container start using `-output_ts_offset`. Do not assume all containers start at zero.

When the track has no copy and the Matroska codec plan copies its codec unchanged (`subrip`, `ass`, `ssa`), the request makes one and converts it, so a single read of the media file answers it and serves every later WebVTT request and Matroska stream of that track. A track the plan converts to SubRip is not copied for a WebVTT request, because the SubRip in between changes cues the direct conversion keeps: it drops `mov_text` markup, and takes text a WebVTT cue escapes, such as `&lt;br&gt;` or `&lt;i&gt;`, for tags. Where such a track sits in Matroska (stored container `mkv` or `webm`; in practice `webvtt`, which is what `yt-dlp --embed-subs` writes, and `text`), the direct conversion reads the whole file, so the request keeps its result instead ([`SubtitleWebVTTKeepsOutput`](../server/cmd/internal/helpers/subtitles.go)): it runs the command above on the media file as a track copy, stores the WebVTT in the track cache, and every later cache miss answers from that file without running FFmpeg. That one read answers the request whatever becomes of the file: WebVTT that could not be kept is still the response, and a conversion that failed is the request's error, since reading the media file again would repeat it. WebVTT from a run FFmpeg logged an error in is served and not kept. FFmpeg exits 0 with what it reached when a file ends early or a read fails, and a kept file would outlive a failure that passes. Only a line from the input's or output's own context counts (`[in#0/matroska,webm @ …] File ended prematurely`, `Read error`, an element it cannot read), as does one with no context, and one of another context that says a read failed: FFmpeg writes a message logged without its line end and the next one on the same line, so a read failure can follow a decoder's text; a decoder's complaints (`[h264 @ …] error while decoding MB`), which a damaged video stream gives on every read while FFmpeg probes it, leave the subtitle packets whole and are dropped, as is a subtitle decoder's about a cue it cannot read (`Invalid UTF-8 in decoded subtitles text`), since that cue is lost the same way on every read and reading the file again would not bring it back; one that ran out of memory (`Error decoding subtitles: Cannot allocate memory`) still counts, since a later read may have the memory ([`readFailures`](../server/cmd/internal/ffmpeg/ffmpeg_subtitles.go)). The same holds wherever this guide says a run logged an error. A Matroska copy from such a run is not kept either: it is set aside beside where the kept one would be, under the same name with `.cut` added, and replaces one set aside before only when it is more bytes. A WebVTT request whose read kept no copy, for that or any other reason, converts the one set aside, the longest so far, instead of reading the media file a second time; when a copy is kept under it meanwhile, which removes the one set aside, it converts the kept one. No stream is served from a copy set aside, and a scheduled extraction converts nothing. It is found and missed as a kept copy is: not for a path that leads to another file by then, nor once the scanner has invalidated the file or the transcode directory has moved. A stream would otherwise read the whole file again for every copy it schedules, so a later such run of the same file is kept when its copy is as many bytes as the one set aside: a file that is itself damaged yields the same every time, and a run that gave less was cut short by something that passes, so its copy is dropped. Two reads that fail at the same byte before the cause passes, with none that got further, therefore leave a short copy until the file changes. Kept WebVTT has no such rule, since the in-memory entry answers its requests meanwhile, for the hour it is not renewed. A SubRip copy a stream left of such a track is not converted in its place. In other containers the direct conversion reads through the container's index, so nothing is kept, and a SubRip copy a stream already left is still converted. The copy, Matroska or kept WebVTT, has the track copy's own budget; the extraction budget in the [settings table](#operational-settings-and-budgets) starts after it and covers the conversion and the direct read below. This copy skips the cache gate and takes no extraction slot, because a viewer is waiting for the cues. A copy already being made of the same track, from the same path, of the same version of the source and in the same form, is joined, not repeated; one begun before the file's own invalidation, for a transcode directory since replaced, or of a source replaced or rewritten since, is not joined, so no request is answered with the cues of the file before a replacement because a read of it was still running. The request's extraction is shared under the same rule, so a request made after the transcode directory moved does not wait on the copy made for the old one: it bypasses the old directory's extraction and may attempt a copy in the new directory if it still needs one. Likewise a request the track cache admits does not join the direct read of one it refused.

The command above reads the media file directly when there is no copy to convert or answer from: the request makes none for the codec, no transcode directory is set or it is nearly full, the file was invalidated after the request began reading its rows, a removal of the file's copies, or of the current transcode directory's earlier cache, is still running, the Matroska copy failed, reached its byte cap or was refused publication, and none is set aside from a read FFmpeg logged an error in, or the start-time probe, the copy's conversion or the read of the kept WebVTT failed. No read of the media file starts once shutdown has begun.

At serve time, positive `start` subtracts the session offset, drops cues ending before it, and clamps a cue spanning it to zero.

### Matroska streams

`/subtitles/{trackIndex}/stream.mkv` supplies one track for a client that can decode and render it. [`SubtitleMatroskaPlanFor`](../server/cmd/internal/helpers/subtitles.go) chooses:

| Stored codec/container | Operation |
| --- | --- |
| `subrip`, `ass`, `ssa`, `hdmv_pgs_subtitle`, `dvb_subtitle` | Copy |
| `dvd_subtitle` with stored container `mkv` | Copy, retaining palette codec data |
| `dvd_subtitle` elsewhere; `xsub`, `dvb_teletext`, `arib_caption`, `hdmv_text_subtitle`, empty codec | Reject with `415` |
| Other codecs | Attempt SubRip conversion, with a hard space (`&nbsp;`, or the `\h` FFmpeg writes for it in `mov_text`) as U+00A0; conversion can still fail |

The argument shape is:

```text
ffmpeg -v error -nostdin [-seek_timestamp 1 -ss <start>] -i <source>
  -copyts -map 0:<stream index> -c:s copy|srt -map_chapters -1 -map_metadata:g -1
  [-ss <start> [-output_ts_offset -<start>]] -flush_packets 1 -f matroska pipe:1
```

Input seek skips work when reading the media file. Output seek drops packets starting before `start` and rebases copied packets; converted tracks additionally need the negative output offset. Cached-track input omits input seek because its first timestamp can be the first cue's timestamp. Unlike WebVTT, a cue beginning before the offset is dropped even if it spans it. Zero/absent start keeps the source packet timeline.

The response is non-seekable `video/x-matroska`, without Range support or a known content length (chunked under HTTP/1.1). A client needing earlier packets must reopen it. Before sending the header, the server parses through Tracks and inserts an empty timestamp-zero Cluster so a sparse track can become ready before its first cue. The relay then writes complete elements and periodic Void keepalives at element boundaries. The keepalive interval also bounds how long a cancelled client holds the stream: a player that cancels a load without closing its socket (Media3 sets a flag and closes once its blocked read returns) keeps FFmpeg and a stream slot until the next bytes arrive. Clients must avoid letting a sparse subtitle input stall video loading in their merged player; no external client's implementation is assumed here.

The stream has a request-owned FFmpeg process. Disconnect/shutdown cancels it; successful EOF waits for process exit. Failure before the primed header returns sanitized `500`; failure afterwards aborts the response rather than reporting clean completion. Stream slots, waiting, retry, and silence intervals appear in the [settings table](#operational-settings-and-budgets).

### Subtitle track cache

After a source-backed Matroska stream stays open through the cache gate, the server schedules a full-file track extraction. Streams of the same track that resolved the same path and plan, for the same cache directory and generation, share an extraction. Extractions take one of two slots server-wide: a source of 8 GiB or more waits for the main slot, so large files are read one at a time, while a smaller source takes whichever slot frees first (preferring the second), so a large copy alone never holds it up: it waits only while both slots are taken. Scheduled extractions read at most two media files at once. A [WebVTT](#webvtt) request for a track without a copy makes one outside the gate and the slots: the Matroska copy when the plan copies the codec unchanged, sharing the file read with a scheduled extraction of the same track, or the track's kept WebVTT when it is a converted text track in Matroska.

Matroska copies preserve source timestamps and use the Matroska codec plan above. Kept WebVTT is the full, unshifted output of the [WebVTT](#webvtt) command. Neither is kept from a run FFmpeg logged an error in, except a Matroska copy as many bytes as the longest set aside before it, as described there. They live at:

```text
<transcode dir>/igloo-subtitle-cache/<movie|episode>/<file id>/<stream index>-<source size>-<source mtime ns>-<source ctime ns>-<source device>-<source inode>[-srt-r3].mkv
<transcode dir>/igloo-subtitle-cache/<movie|episode>/<file id>/<stream index>-<source size>-<source mtime ns>-<source ctime ns>-<source device>-<source inode>-r3.vtt
<transcode dir>/igloo-subtitle-cache/<movie|episode>/<file id>/<stream index>-<source size>-<source mtime ns>-<source ctime ns>-<source device>-<source inode>[-srt-r3].mkv.cut
```

The last is a Matroska copy set aside from a run FFmpeg logged an error in.

The name holds the filesystem identity the scanner's [file-change detection](library-scanning.md#file-change-detection) compares. A source replaced or rewritten keeping its size and modification time therefore has another name, and its old copy is never found for it, whether or not an invalidation removed that copy: the removal can fail, a rescan removes copies only in the transcode directory current at the time, and a restart forgets the invalidation. Whatever makes the scanner probe a file again also renames its copies, so they are made again. `-srt` marks a copy converted to SubRip. `-r3` is the revision of what Igloo's FFmpeg converts, kept WebVTT and SubRip copies: it is raised with a build that writes cues another way, so a conversion of an earlier build is not found and is made again, which reads the media file once more, instead of keeping that build's faults. A plain copy has none, since every build copies the same cues. A request finds only the copy made in the form it resolved, so a copy made with the plan of the file's rows before a rescan is not served. A track can have a Matroska copy, which its streams read, and kept WebVTT, which its WebVTT requests read.

Publication renames a temporary file only after clean exit, a source whose identity in the name is unchanged, unchanged transcode root, and no invalidation of that file's copies or of the whole cache since the copy began. A copy is made of the file the source path leads to once its links are resolved: that resolved path is what is checked before and after the run and what FFmpeg is given, so a link pointed at another file during the read changes neither. FFmpeg still opens a path, so a directory above the file swapped for another and back within one run is not seen. A source that cannot be found starts no copy. Another file's invalidation does not refuse it, so copies made while a scan commits files are kept. A stream or WebVTT request that began reading the file's rows before the file's invalidation may hold the path, stream and plan of what the scanner replaced: from the invalidation on, the cache admits no lookup and no new copy from it, and a refused lookup returns no copy and removes nothing as stale. Admission is checked as a lookup or a copy begins: one admitted just before the invalidation can still return a pathname the removal is about to delete, or run its extraction, but that copy is not published. Copies reaching the byte cap are discarded even if FFmpeg exits successfully; WebVTT that large is never written. Low free space skips copying. The settings table owns the gate, concurrency, size, timeout, and retention values.

Serving a copy updates its mtime for retention. A lookup for a Matroska copy removes the track's Matroska copies under any other name, those of an earlier version of the source or of another plan, and a lookup for kept WebVTT removes the track's other kept WebVTT; neither removes the other kind. A Matroska lookup also removes a copy set aside under another name of the same stream, as stale, unless it was set aside or used less than a minute before the lookup's stat of the source, or since: a lookup names copies from a stat taken before the cache lock, so a newer one may be that of a source replaced meanwhile, whose length a later read is measured against. The scanner's invalidation and the sweeps remove what lookups leave. Keeping a copy removes the one set aside for the same version of the source, and a copy set aside is retained and swept as a kept one is. A copy a Matroska stream cannot open, or that breaks off mid-stream, is deleted: the stream that could not open it reads the source instead, the one it broke off under is cut, and later work uses the source. A copy whose WebVTT conversion fails is kept, since a stream may still be able to use it, as is kept WebVTT that could not be read: that request falls back to the source as described under [WebVTT](#webvtt), unless the extraction budget ran out while it waited on the read, which ends the request with an error, and a later WebVTT cache miss tries the copy again. A client disconnect alone does not invalidate a copy. Startup/periodic sweeps remove unused copies, expired temporary files, and empty directories. While a technical invalidation's removal runs, the cache refuses lookups and new copy attempts for that file in the directory being removed: a WebVTT request whose lookups and copy attempt are all refused reads the source and leaves no copy, and a scheduled stream copy checks admission when its gate passes and again once it holds a slot. Moving the transcode directory schedules removal of the old subtitle-cache subtree; should that directory be set again before the removal ends, the cache refuses every file there until it does. HLS startup cleanup does not remove this cache.

## Operational settings and budgets

This is the single reference for operational defaults and fixed budgets in this guide. Environment settings read at startup are distinct from values that seed the first Settings row. After that row exists, change seeded values in Settings. Profile encoding values live in the [video](#profiles-and-remux-fallback) and [audio](#audio-selection-and-encoding) tables instead.

| Setting or budget | Current value/default | Scope/source |
| --- | --- | --- |
| `IGLOO_FFMPEG_PATH`, `IGLOO_FFPROBE_PATH` | Unset: command on `PATH`. A bare name is looked up on `PATH`; a relative path with a directory, such as `./ffmpeg`, is anchored to the server's working directory | `externalbin` only; `mediabin` |
| `TRANSCODE_DIR` | `./transcode` | Seeds Settings; writable HLS/subtitle workspace |
| `HARDWARE_ACCELERATION_DEVICE` | `cpu`; choices `cpu`, `apple`, `nvidia`, `intel` | Seeds Settings; effective device depends on probes |
| `HLS_MAX_CPU_TRANSCODES` | `max(1, runtime.NumCPU()/4)` | Startup environment; `hls_limiter.go` |
| `HLS_MAX_HW_TRANSCODES` | 3 | Startup environment; hardware video encodes |
| `HLS_MAX_SESSIONS_PER_USER` | 3 | Startup environment; personal cached + in-flight sessions |
| Invalid limiter environment value | Fall back to default unless a positive integer | `configuredPositiveInt` |
| Effective transcode height cap | CPU 1080; hardware 2160 | `HLSMaxTranscodeHeight` |
| Fallback upload headroom | 0.8 × configured upload Mbps; unset means no bandwidth cap | `hlsBandwidthHeadroomFactor` |
| Personal / room idle TTL; sweep | 5 min / 30 min; 1 min | `hls_session.go` |
| Idle same-owner encode reclaim threshold | 30 s | `hlsIdlePermitReclaimThreshold` |
| `HLS_THROTTLE` | `true` | Startup environment; `false` lets FFmpeg run to the end of the file |
| Throttle pause / resume mark; check interval | 180 s / below 120 s of output past the furthest requested segment; 5 s; personal transcodes only | `hls_throttle.go` |
| Personal permit wait / room permit wait | 15 s / none | `hlsTranscodeAcquireWait` |
| Shared-creation attempts after leader cancellation | 3 | `hlsSessionFlightAttempts` |
| Free-space floor for HLS starts and subtitle copies | 2 GiB | `hlsMinFreeTranscodeBytes` |
| Remux preflight | 4 fragments; up to 30 s; 250 ms polling | Remux/session handler constants |
| Manifest readiness / asset readiness | 30 s / 120 s; 25 ms polling | `hls_handler.go` |
| HLS `Retry-After`: capacity/storage/shutdown / output not ready | 5 s / 1 s | Limiter and handler constants |
| Segment target / synthesized target duration | 4 s / 8 s | HLS constants and playlist builder |
| Unknown playlist frame rate | 24 fps | `hlsFallbackFrameRate` |
| Read-rate speed / initial burst | 4× / 60 s | `ffmpeg_hls.go` |
| VFR relative tolerance | 0.5% | `hlsVFRRelativeTolerance` |
| Start-at/past-duration clamp | 5 s before end, floored to whole seconds; minimum zero | `normalizedHLSStartSec` |
| Actual-start seek measurement / first-manifest wait, which also bounds a measurement run before FFmpeg | 15 s / 5 s | `hls_actual_start.go` |
| Copy-video resume delay threshold after the keyframe's decode time / maximum initial Dolby silence from the padding origin | 3 s / 18 s | `hlsLateAudioSec` / `hlsMaxAudioPadSec` |
| Padded Dolby sessions, maximum single FFmpeg allocation | 80 MiB | `ffmpeg_hls.go` |
| Metadata probe / capability probe | 60 s / 5 s per probe, 60 s when repeated | ffprobe metadata / FFmpeg capabilities |
| Web room drift threshold: playing / paused; end tolerance; press resend limit | 1.5 s / 0.05 s; 0.1 s; 30 s | `WATCH_ROOM_*` in `web/src/lib/constants.ts` |
| Successful room-membership cache | 30 s | `watch_room_auth.go` |
| HTTP shutdown grace | 10 s | Server shutdown |
| HLS stderr tail | Last 20 lines | `ffmpeg_hls.go` |
| WebVTT extraction (after any track copy) / source-start probe | 30 min / 10 s within extraction | `subtitle_handler.go` |
| WebVTT cache idle TTL / sweep | 1 h (from its publish for WebVTT that may be missing cues) / 10 min | Subtitle cache constants |
| Subtitle stream slots / acquisition wait / `Retry-After` | 8 / 3 s / 2 s | `subtitle_stream_handler.go` |
| Subtitle stream silence keepalive | 3 s at element boundaries | `subtitleStreamKeepalive` |
| Track-copy gate / concurrency (both for scheduled copies only) / timeout / byte cap (Matroska copies and kept WebVTT) | 30 s / 1 large + 1 small (under 8 GiB) / 3 h / 512 MiB | `subtitle_track_cache.go` |
| Track-copy retention / sweep | 30 days since use / startup then daily | Subtitle track cache |
| Web keepalive | 2 min | `HLS_SESSION_KEEPALIVE_INTERVAL_MS` |
| Web capacity retries / missing-header fallback delay | 6 / 5 s | `HLS_CAPACITY_RETRY_*` |
| Web segment-not-ready retries | 3 fresh attempts after initial failure | `HLS_SEGMENT_NOT_READY_MAX_RETRIES` |
| Web no-answer retry delays | 2, 4, 8 s | `HLS_NETWORK_RECOVERY_DELAYS_MS` |
| Web lost-session budget / minimum spacing / incident interval | 3 / 2 s / 60 s | `HLS_SESSION_LOST_*` |
| Web HLS load / fragment timeout | 120 s / 150 s | `HLS_JS_*LOAD_TIMEOUT_MS` |
| Web HLS rewind / forward rebase threshold / seek settling | 10 s / 120 s / 250 ms | Web playback constants |
| Web direct metadata timeout, started again each time the tab is shown | 10 s | `DIRECT_PLAY_STALL_TIMEOUT_MS` |
| Web final-trailer warm-up | 20 s | `PREROLL_MOVIE_WARMUP_SEC` |

Media libraries need read access; application cache/transcode directories need write access. A source with missing or corrupt seek tables can make input seeking slow even with these request budgets. Budgets limit waiting, not source I/O throughput. See [README configuration](../README.md#configuration) and [.env.example](../.env.example) for broader application configuration.

## Verification and maintenance

Use the root Make targets with the pinned payloads. `make media-bin` installs them and links them as `ffmpeg` and `ffprobe` in `server/dist/media-bin/`. CI does the same:

```bash
make media-bin
export PATH="$PWD/server/dist/media-bin:$PATH"
make test-server
make test-web
make test-openapi
```

These tests provide complementary evidence:

| Area | Existing coverage |
| --- | --- |
| Binary extraction/resolution and probes | `mediabin_test.go`, `binary_externalbin_test.go` (shared FFmpeg/ffprobe lifecycle), `capabilities_test.go`, `capabilities_externalbin_test.go` (probes end with a killed server) |
| Probed metadata and scanner persistence | `ffprobe_metadata_test.go`, scanner stream/fingerprint/probe integration tests |
| Direct/range/conditional serving | API `openapi_media_contract_test.go`, `stream_file_test.go`, `movie_handler_test.go`, `watch_room_media_handler_test.go` |
| HLS keys, admission, eviction, shutdown, HTTP | API `hls_session_test.go`, `hls_registry_test.go`, `hls_limiter_test.go`, `shutdown_test.go`, `hls_handler_test.go` |
| Remux safety | FFmpeg `remux_validator_test.go`; box reader `isobmff_test.go`; API `hls_remux_safety_test.go` |
| Profiles, audio, hardware arguments, real CPU output | Helpers profile tests; API `hls_decision_test.go`; FFmpeg `ffmpeg_hls_test.go`, `ffmpeg_hls_externalbin_test.go` |
| Seeking and playlists | API `hls_actual_start_test.go`, `hls_playlist_test.go`; FFmpeg `ffmpeg_seek_landing*_test.go`, segment-count tests |
| Subtitle timing, caching, transport | `ffmpeg_subtitles_test.go`, `ffmpeg_subtitles_externalbin_test.go`; API subtitle tests including real-FFmpeg HTTP tests; `matroska_stream_test.go` |
| Web policies | Playback/direct-probe utilities, player/page, seek/recovery, capacity, keepalive, and watch-room unit tests under `web/src` |

Real-FFmpeg tests cover generated fixtures, including CPU HLS, H.264 remux, HEVC HDR10 remux of an open-GOP fixture (`server/cmd/internal/ffmpeg/testdata`, made once with libx265 because Igloo's FFmpeg has no HEVC encoder) whose CRA sync samples validate, explicit Dolby audio codec/layout/channel/sample-rate checks and decoded signal contribution (including nonzero starts and isolated center/surround/LFE mixes, and LFE kept in 2.1, 3.1, and 4.1), deinterlacing, rotation, BT.601 matrix conversion, copied/converted subtitle timestamps, and where copy-video seeks land in B-frame Matroska and MP4 sources. Hardware argument tests use constructed capabilities; they do not establish NVIDIA, Intel, or Apple playback correctness. External-client behavior requires testing that client.

Keep argument construction centralized in the FFmpeg wrapper. When media behavior changes, update this guide and relevant tests; update OpenAPI for contract changes and run route coverage after route changes. Profile/device changes also require reviewing playback-settings responses, client choices, and configuration docs. Follow [repository guidelines](../AGENTS.md) and the scoped server/web guidelines for required checks.
