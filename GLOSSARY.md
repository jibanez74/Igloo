# Igloo

A self-hosted media center: a home server that catalogs a library and streams it to browsers and TV clients.

## Playback

**HLS session**:
One FFmpeg run that writes a stream of a single title for one viewer or one **Watch room**, starting at a given position.
_Avoid_: transcode job, stream

**HLS playback decision**:
What an **HLS session** streams (profile, tracks, device, and whether video and audio are copied or encoded), decided from the stored streams, the request, the server's settings and its FFmpeg build.
_Avoid_: plan, playback plan

**Remux**:
An **HLS session** that copies the source video instead of encoding it, kept only while the source passes the **Remux safety verdict**.
_Avoid_: direct stream, passthrough

**Remux safety verdict**:
The stored judgment of whether a file's video can be copied into HLS segments, earned by a preflight of the first segments.
_Avoid_: remux cache, validation result

**Watch room**:
A shared viewing of one title by several viewers, all served by the same **HLS session**.
_Avoid_: party, group session
