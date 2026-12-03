-- Startup reapplies this schema; object creation and seed inserts must remain idempotent.

-- Accounts, settings, and authentication

-- Device playback preferences (profile, bandwidth, languages) stay in the
-- browser; account-scoped preferences live in user_preferences below.
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  email TEXT NOT NULL UNIQUE,
  password TEXT NOT NULL,
  is_admin BOOLEAN NOT NULL DEFAULT false,
  avatar TEXT,
  pin TEXT CHECK (pin GLOB '[0-9][0-9][0-9][0-9]'),
  -- Copied into each cookie session at login; a password change bumps it, so
  -- every session from before the change stops matching.
  session_version INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_user_name ON users (name);

-- Account-scoped playback preferences (trailer pre-roll). A missing row means
-- the defaults; only these values are stored, never trailers.
CREATE TABLE IF NOT EXISTS user_preferences (
  user_id INTEGER PRIMARY KEY NOT NULL REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  trailers_enabled BOOLEAN NOT NULL DEFAULT false,
  trailers_count INTEGER NOT NULL DEFAULT 2 CHECK (trailers_count BETWEEN 1 AND 5),
  trailers_source TEXT NOT NULL DEFAULT 'both' CHECK (trailers_source IN ('library', 'theaters', 'both')),
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS settings (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tmdb_key TEXT,
  spotify_client_id TEXT,
  spotify_client_secret TEXT,
  -- Apple lookups need no credentials; this turns them off. Read at each music
  -- scan start.
  enable_apple_lookups BOOLEAN NOT NULL DEFAULT true,
  -- MusicBrainz lookups need no credentials either; the music background
  -- worker reads both at each pass. The URL may name a mirror.
  enable_musicbrainz BOOLEAN NOT NULL DEFAULT true,
  musicbrainz_url TEXT NOT NULL DEFAULT 'https://musicbrainz.org',
  -- TheAudioDB's personal key; NULL reads it with the public key. The
  -- fanart.tv key; NULL leaves fanart.tv out. Read at each pass too.
  theaudiodb_key TEXT,
  fanarttv_key TEXT,
  hardware_acceleration_device TEXT CHECK (
    hardware_acceleration_device IN ('cpu', 'apple', 'nvidia', 'intel')
  ),
  enable_watcher BOOLEAN NOT NULL DEFAULT false,
  download_images BOOLEAN NOT NULL DEFAULT false,
  movies_dir TEXT,
  shows_dir TEXT,
  music_dir TEXT,
  server_upload_mbps REAL,
  static_dir TEXT NOT NULL DEFAULT 'static',
  transcode_dir TEXT NOT NULL DEFAULT 'transcode'
);

-- The constant expression limits application settings to a single row.
CREATE UNIQUE INDEX IF NOT EXISTS idx_settings_singleton ON settings ((1));

CREATE TABLE IF NOT EXISTS sessions (
  token TEXT PRIMARY KEY,
  data BLOB NOT NULL,
  expiry REAL NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_sessions_expiry ON sessions (expiry);

-- Long-lived bearer tokens are stored as hashes.
CREATE TABLE IF NOT EXISTS devices (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  platform TEXT NOT NULL DEFAULT '',
  app_version TEXT,
  token_hash TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  last_used_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_devices_user_id ON devices (user_id);

CREATE INDEX IF NOT EXISTS idx_devices_last_used_at ON devices (last_used_at);

-- Shared catalog metadata

CREATE TABLE IF NOT EXISTS production_companies (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  tmdb_id INTEGER NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS artist (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  tmdb_id INTEGER NOT NULL UNIQUE,
  profile TEXT,
  profile_source TEXT
);

CREATE TABLE IF NOT EXISTS genres (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tag TEXT NOT NULL,
  genre_type TEXT NOT NULL CHECK (genre_type IN ('movie', 'show', 'music')),
  UNIQUE (tag, genre_type)
);

CREATE TABLE IF NOT EXISTS extra_videos (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  external_id TEXT UNIQUE,
  key TEXT NOT NULL,
  type TEXT NOT NULL CHECK (type IN ('trailer', 'special_feature', 'other')),
  site TEXT NOT NULL CHECK (site IN ('youtube', 'vimeo', 'other'))
);

-- Music catalog and scanner metadata

CREATE TABLE IF NOT EXISTS musicians (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE,
  sort_name TEXT NOT NULL,
  summary TEXT,
  spotify_id TEXT UNIQUE,
  -- The MusicBrainz artist most of the artist's credits carry in their tags.
  -- Not unique: tags decide what an artist is, so two artists may share one.
  musicbrainz_id TEXT,
  thumb TEXT,
  thumb_source TEXT,
  -- A wide background image of the artist, from TheAudioDB or fanart.tv.
  fanart TEXT,
  fanart_source TEXT,
  -- The provider an admin fixed the artist's match on (Fix match); NULL while
  -- the background lookups choose it. See albums.match_locked.
  match_locked TEXT CHECK (match_locked IN ('musicbrainz', 'spotify')),
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Keep this expression aligned with GetMusiciansAlphabetical in queries/musicians.sql.
CREATE INDEX IF NOT EXISTS idx_musicians_alpha ON musicians (
  CASE
    WHEN UPPER(SUBSTR(sort_name, 1, 1)) BETWEEN 'A' AND 'Z' THEN UPPER(SUBSTR(sort_name, 1, 1))
    ELSE '#'
  END,
  sort_name
);

CREATE TABLE IF NOT EXISTS albums (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  sort_title TEXT NOT NULL,
  spotify_id TEXT UNIQUE,
  -- Apple's match; an album the background lookups matched on Spotify before
  -- keeps that id too.
  apple_id INTEGER UNIQUE,
  -- The MusicBrainz release and release group most of the album's tracks carry
  -- in their tags. Not unique, like musicians.musicbrainz_id.
  musicbrainz_release_id TEXT,
  musicbrainz_release_group_id TEXT,
  album_type TEXT CHECK (album_type IN ('album', 'single', 'compilation')),
  musician TEXT,
  release_date TEXT,
  year INTEGER,
  total_tracks INTEGER,
  cover TEXT,
  cover_source TEXT,
  -- The URL of the copy of the album's own art, a folder image or a picture
  -- embedded in a track, under <static_dir>/local/albums/<id>/. It wins over
  -- cover_source, and the artwork syncer never touches it.
  cover_local TEXT,
  -- The provider an admin fixed the album's match on (Fix match); NULL while
  -- the background lookups choose it. The locked match's values come before
  -- the tags' and every other lookup provider's (the album's own art and
  -- Apple Music's cover still win over its cover), and the lookups never
  -- search for the album: a refresh fetches the match again by its id.
  match_locked TEXT CHECK (match_locked IN ('musicbrainz', 'spotify')),
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- NULL and empty album artists share one identity. Keep UpsertAlbum's conflict
-- target in queries/albums.sql aligned with this expression.
CREATE UNIQUE INDEX IF NOT EXISTS idx_albums_title_musician ON albums (title, COALESCE(musician, ''));

-- Keep this expression aligned with GetAlbumsAlphabetical in queries/albums.sql.
CREATE INDEX IF NOT EXISTS idx_albums_alpha ON albums (
  CASE
    WHEN UPPER(SUBSTR(title, 1, 1)) BETWEEN 'A' AND 'Z' THEN UPPER(SUBSTR(title, 1, 1))
    ELSE '#'
  END,
  UPPER(title)
);

-- Ascending on purpose: GetLatestAlbums reads it backwards, which yields
-- created_at DESC, id DESC - exactly its ORDER BY.
CREATE INDEX IF NOT EXISTS idx_albums_created_at ON albums (created_at);

CREATE TABLE IF NOT EXISTS tracks (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  sort_title TEXT NOT NULL,
  file_path TEXT NOT NULL UNIQUE,
  file_name TEXT NOT NULL,
  container TEXT NOT NULL CHECK (container IN ('mp3', 'flac', 'm4a', 'opus', 'ogg', 'aiff', 'aif', 'wav')),
  mime_type TEXT NOT NULL CHECK (
    mime_type IN ('audio/mpeg', 'audio/flac', 'audio/mp4', 'audio/ogg', 'audio/aiff', 'audio/wav')
  ),
  codec TEXT NOT NULL,
  size INTEGER NOT NULL,
  track_index INTEGER NOT NULL,
  duration INTEGER NOT NULL,
  disc INTEGER NOT NULL,
  channels TEXT NOT NULL,
  channel_layout TEXT NOT NULL,
  bit_rate INTEGER NOT NULL,
  profile TEXT NOT NULL,
  release_date TEXT,
  year INTEGER,
  composer TEXT,
  copyright TEXT,
  language TEXT,
  -- spotify_id and apple_id are not unique: two files of one recording are
  -- both that track. explicit is the flag of whichever provider paired the
  -- track; false also covers unknown.
  spotify_id TEXT,
  apple_id INTEGER,
  explicit BOOLEAN NOT NULL DEFAULT false,
  album_id INTEGER,
  musician_id INTEGER,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (album_id) REFERENCES albums (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (musician_id) REFERENCES musicians (id) ON DELETE SET NULL ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_track_album ON tracks (album_id, disc, track_index);

CREATE INDEX IF NOT EXISTS idx_track_musician ON tracks (musician_id);

-- Keep this expression aligned with GetTracksAlphabetical in queries/tracks.sql.
CREATE INDEX IF NOT EXISTS idx_track_alpha ON tracks (
  CASE
    WHEN UPPER(SUBSTR(title, 1, 1)) BETWEEN 'A' AND 'Z' THEN UPPER(SUBSTR(title, 1, 1))
    ELSE '#'
  END,
  UPPER(title)
);

-- Supports reconciliation of album dates from current track contributions.
CREATE INDEX IF NOT EXISTS music_track_dates ON tracks (album_id, release_date);

CREATE TABLE IF NOT EXISTS track_musicians (
  track_id INTEGER NOT NULL,
  musician_id INTEGER NOT NULL,
  PRIMARY KEY (track_id, musician_id),
  FOREIGN KEY (track_id) REFERENCES tracks (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (musician_id) REFERENCES musicians (id) ON DELETE CASCADE ON UPDATE CASCADE
);

-- Finds an artist's tracks, in track_id order, without a scan of the table.
CREATE INDEX IF NOT EXISTS idx_track_musicians_musician_track ON track_musicians (musician_id, track_id);

-- Genre links record their source. Spotify stopped supplying genres to this
-- app in 2026, so the scanner writes only local rows; the provenance column is
-- retained. The same applies to album_genres.
CREATE TABLE IF NOT EXISTS musician_genres (
  musician_id INTEGER NOT NULL,
  genre_id INTEGER NOT NULL,
  source TEXT NOT NULL DEFAULT 'local' CHECK (source IN ('local', 'spotify')),
  PRIMARY KEY (musician_id, genre_id, source),
  FOREIGN KEY (musician_id) REFERENCES musicians (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (genre_id) REFERENCES genres (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE IF NOT EXISTS musician_albums (
  musician_id INTEGER NOT NULL,
  album_id INTEGER NOT NULL,
  PRIMARY KEY (musician_id, album_id),
  FOREIGN KEY (musician_id) REFERENCES musicians (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (album_id) REFERENCES albums (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_musician_albums_album ON musician_albums (album_id);

CREATE TABLE IF NOT EXISTS track_genres (
  track_id INTEGER NOT NULL,
  genre_id INTEGER NOT NULL,
  PRIMARY KEY (track_id, genre_id),
  FOREIGN KEY (track_id) REFERENCES tracks (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (genre_id) REFERENCES genres (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE IF NOT EXISTS album_genres (
  album_id INTEGER NOT NULL,
  genre_id INTEGER NOT NULL,
  source TEXT NOT NULL DEFAULT 'local' CHECK (source IN ('local', 'spotify')),
  PRIMARY KEY (album_id, genre_id, source),
  FOREIGN KEY (album_id) REFERENCES albums (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (genre_id) REFERENCES genres (id) ON DELETE CASCADE ON UPDATE CASCADE
);

-- Scanner aliases use Go's Unicode trim/lower normalization; display spelling
-- and explicit sort tags do not define identity. Album and genre aliases use
-- the same normalization.
CREATE TABLE IF NOT EXISTS music_artist_identity (
  identity_key TEXT PRIMARY KEY,
  musician_id INTEGER NOT NULL REFERENCES musicians (id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS music_artist_identity_owner ON music_artist_identity (musician_id);

CREATE TABLE IF NOT EXISTS music_album_identity (
  title_key TEXT NOT NULL,
  artist_key TEXT NOT NULL,
  album_id INTEGER NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
  PRIMARY KEY (title_key, artist_key)
);

CREATE INDEX IF NOT EXISTS music_album_identity_owner ON music_album_identity (album_id);

CREATE TABLE IF NOT EXISTS music_genre_identity (
  identity_key TEXT PRIMARY KEY,
  genre_id INTEGER NOT NULL REFERENCES genres (id) ON DELETE CASCADE
);

-- Original tags support enrichment and the votes over an album's or artist's
-- tracks without probing files again. artist_tag is the artist the scan used,
-- from the tag or the file's path. The Apple ids are the catalog ids an iTunes
-- Store purchase carries; NULL when the file has none. artists_tag is the
-- ARTISTS tag's names joined with ';': two or more are the track's credits,
-- and a single one names only its lead artist. The MusicBrainz ids are the ones the
-- file's tags carry (lists joined with ';' in credit order), NULL when absent
-- or not UUIDs; the album's ids are their majority. track_total and
-- disc_total are 0 when untagged. picture_stream is the index of the picture
-- the file embeds, its front cover when it marks one; NULL without one.
-- path_dependent marks a file whose name or folders can give it its title,
-- album, artist or track number, or gave it its disc number: a move resolves
-- it again (see ForgetTrackFingerprintHash).
CREATE TABLE IF NOT EXISTS music_track_metadata (
  track_id INTEGER PRIMARY KEY REFERENCES tracks (id) ON DELETE CASCADE,
  artist_tag TEXT NOT NULL,
  artist_sort TEXT NOT NULL,
  album_sort TEXT NOT NULL,
  apple_track_id INTEGER,
  apple_album_id INTEGER,
  artists_tag TEXT NOT NULL DEFAULT '',
  mb_recording_id TEXT,
  mb_release_id TEXT,
  mb_release_group_id TEXT,
  mb_artist_ids TEXT,
  mb_album_artist_ids TEXT,
  isrc TEXT,
  label TEXT,
  compilation BOOLEAN NOT NULL DEFAULT false,
  track_total INTEGER NOT NULL DEFAULT 0,
  disc_total INTEGER NOT NULL DEFAULT 0,
  picture_stream INTEGER,
  path_dependent BOOLEAN NOT NULL DEFAULT false
);

-- Explicit credit sort values contribute at most one vote per track and artist.
CREATE TABLE IF NOT EXISTS music_credit_metadata (
  track_id INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
  musician_id INTEGER NOT NULL REFERENCES musicians (id) ON DELETE CASCADE,
  sort_name TEXT NOT NULL,
  FOREIGN KEY (track_id, musician_id) REFERENCES track_musicians (track_id, musician_id) ON DELETE CASCADE,
  PRIMARY KEY (track_id, musician_id, sort_name)
);

-- track_id before sort_name: the artist-sort vote groups an artist's credits by
-- track, and this order hands them over already grouped instead of sorting them.
CREATE INDEX IF NOT EXISTS music_credit_metadata_votes ON music_credit_metadata (musician_id, track_id, sort_name);

-- The MusicBrainz artist id a track's tags give each credit, paired by
-- position only when the tag holds one id per credit. Each row is a track's
-- one vote for musicians.musicbrainz_id: when two credits of a track resolve
-- to one artist, or a merge brings a second id, the first id stays.
CREATE TABLE IF NOT EXISTS music_credit_ids (
  track_id INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
  musician_id INTEGER NOT NULL REFERENCES musicians (id) ON DELETE CASCADE,
  musicbrainz_id TEXT NOT NULL,
  FOREIGN KEY (track_id, musician_id) REFERENCES track_musicians (track_id, musician_id) ON DELETE CASCADE,
  PRIMARY KEY (track_id, musician_id)
);

-- The id vote reads one artist's rows.
CREATE INDEX IF NOT EXISTS music_credit_ids_votes ON music_credit_ids (musician_id, musicbrainz_id);

-- Provider values are fallbacks for what the album's tracks leave out, the
-- keyless ones first: the MusicBrainz date, then the Spotify one, when no
-- valid local track date remains; the release and release group MusicBrainz
-- matched when no track carries one; and the type and track count Apple, then
-- MusicBrainz, then Spotify give. Spotify, the optional backup, is asked only
-- about albums neither Apple nor MusicBrainz matched.
-- local_cover_fingerprint hashes the static directory albums.cover_local's
-- copy is in and every source up to the one it was copied from (path, size,
-- modification time and, for a folder image, its permissions), so an unchanged choice is not copied again.
CREATE TABLE IF NOT EXISTS music_album_metadata (
  album_id INTEGER PRIMARY KEY REFERENCES albums (id) ON DELETE CASCADE,
  -- The album type and track count Apple gives; albums.album_type takes the
  -- type unless most of the album's tracks carry the compilation flag.
  apple_album_type TEXT CHECK (apple_album_type IN ('album', 'single', 'compilation')),
  apple_total_tracks INTEGER,
  local_cover_fingerprint TEXT,
  musicbrainz_release_id TEXT,
  musicbrainz_release_group_id TEXT,
  musicbrainz_date TEXT,
  -- Apple's type wins over this one.
  musicbrainz_album_type TEXT CHECK (musicbrainz_album_type IN ('album', 'single', 'compilation')),
  musicbrainz_total_tracks INTEGER,
  -- What the album's Spotify match gives; Apple's and MusicBrainz's win.
  spotify_date TEXT,
  spotify_album_type TEXT CHECK (spotify_album_type IN ('album', 'single', 'compilation')),
  spotify_total_tracks INTEGER,
  -- The covers the Cover Art Archive and fanart.tv have for the album's
  -- release group, and the one its Spotify match has, and the one of them the
  -- lookup stages last gave albums.cover_source: an album with no other cover
  -- takes the first found, in that order, and a cover Apple set since stays.
  caa_cover TEXT,
  fanarttv_cover TEXT,
  spotify_cover TEXT,
  art_cover TEXT,
  -- The release group caa_cover and fanarttv_cover were found for. It
  -- outlives the outcomes a refresh or a key change forgets, so a lookup
  -- that then fails keeps covers still the album's group's.
  art_group TEXT
);

-- What the background worker found for an artist beyond its tags.
CREATE TABLE IF NOT EXISTS music_musician_metadata (
  musician_id INTEGER PRIMARY KEY REFERENCES musicians (id) ON DELETE CASCADE,
  -- The MusicBrainz artist a matched release credits under the artist's
  -- name, or the one artist a search by name found; the id most of the
  -- artist's tagged credits carry wins over it.
  musicbrainz_id TEXT,
  -- The photos and backgrounds TheAudioDB and fanart.tv have for the artist,
  -- and the photo of its Spotify match; musicians.thumb_source and
  -- fanart_source take the first found, in that order.
  audiodb_thumb TEXT,
  audiodb_fanart TEXT,
  fanarttv_thumb TEXT,
  fanarttv_fanart TEXT,
  spotify_thumb TEXT,
  -- The MusicBrainz artist id the TheAudioDB and fanart.tv values, and the
  -- biography, were found for. It outlives the outcomes a refresh or a key
  -- change forgets, so a lookup that then fails keeps what is still the
  -- artist's, and an artist that lost its id loses them.
  art_id TEXT
);

-- Cached provider outcomes survive rescans, one per entity and provider, so
-- each provider's lookups keep their own status, reason and backoff. Apple,
-- which a scan looks albums up on, is the one provider that decides what an
-- album is: two local albums of one Apple collection merge. The providers the
-- background worker asks, MusicBrainz, the art services and Spotify, never
-- merge anything: a Spotify id another album or artist holds is recorded as
-- unmatched, reason claimed.
-- Entity type determines the owner; maintenance triggers remove entries when that owner is
-- deleted. A miss keeps the best
-- candidate's name and score so it can be explained. attempts counts the runs
-- (scans or worker passes) in a row whose lookup failed, failed_at is the
-- start (unix milliseconds) of the latest of them, so one run counts once, and
-- from the second, retry_after (unix seconds) holds the entity back until then.
CREATE TABLE IF NOT EXISTS music_provider_matches (
  entity_type TEXT NOT NULL CHECK (entity_type IN ('album', 'musician', 'track')),
  entity_id INTEGER NOT NULL,
  provider TEXT NOT NULL CHECK (provider IN ('spotify', 'apple', 'musicbrainz', 'coverartarchive', 'theaudiodb', 'fanarttv')),
  status TEXT NOT NULL CHECK (status IN ('matched', 'failed', 'unmatched')),
  reason TEXT,
  candidate TEXT,
  score INTEGER,
  attempts INTEGER NOT NULL DEFAULT 0,
  failed_at INTEGER,
  retry_after INTEGER,
  PRIMARY KEY (entity_type, entity_id, provider)
);

-- Successful scanner baselines; size remains on the catalog row. Filesystem
-- identifiers are unsigned decimal text and SHA-256 is a 32-byte blob.
CREATE TABLE IF NOT EXISTS track_file_fingerprints (
  track_id INTEGER PRIMARY KEY NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
  mtime_ns INTEGER NOT NULL,
  ctime_ns INTEGER NOT NULL,
  device TEXT NOT NULL,
  inode TEXT NOT NULL,
  sha256 BLOB NOT NULL CHECK (typeof(sha256) = 'blob' AND length(sha256) = 32)
);

-- Movies and playback metadata

CREATE TABLE IF NOT EXISTS movies (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  file_path TEXT NOT NULL UNIQUE,
  file_name TEXT NOT NULL,
  size INTEGER NOT NULL,
  container TEXT NOT NULL CHECK (container IN ('mkv', 'mp4', 'avi', 'mov', 'm4v', 'webm')),
  mime_type TEXT NOT NULL,
  adult BOOLEAN NOT NULL,
  tmdb_id INTEGER,
  imdb_id TEXT,
  poster_path TEXT,
  poster_path_source TEXT,
  backdrop_path TEXT,
  backdrop_path_source TEXT,
  language TEXT,
  year INTEGER,
  release_date TEXT,
  overview TEXT,
  tag_line TEXT,
  certification TEXT,
  critic_rating REAL,
  audience_rating REAL,
  revenue REAL,
  budget REAL,
  run_time INTEGER,
  duration REAL,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_movies_tmdb_id ON movies (tmdb_id);

-- Keep this expression and tie-breaker aligned with GetMoviesLibraryAsc/Desc.
CREATE INDEX IF NOT EXISTS idx_movies_title ON movies (LOWER(title), id);

-- Ascending, like idx_shows_created_at: read backwards it yields created_at
-- DESC with rowid DESC, the latest row's whole ORDER BY.
CREATE INDEX IF NOT EXISTS idx_movies_created_at ON movies (created_at);

-- Stream indices are absolute ffprobe indices, including gaps from excluded streams.
CREATE TABLE IF NOT EXISTS video_streams (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  movie_id INTEGER NOT NULL,
  stream_index INTEGER NOT NULL,
  codec TEXT NOT NULL,
  codec_profile TEXT,
  codec_level INTEGER,
  bit_rate INTEGER NOT NULL,
  width INTEGER NOT NULL,
  height INTEGER NOT NULL,
  coded_width INTEGER,
  coded_height INTEGER,
  aspect_ratio TEXT,
  frame_rate REAL NOT NULL,
  avg_frame_rate TEXT,
  bit_depth INTEGER,
  pixel_format TEXT,
  color_range TEXT,
  color_space TEXT,
  color_primaries TEXT,
  color_transfer TEXT,
  -- ffprobe tt/bb/tb/bt values indicate interlacing; NULL is treated as progressive.
  field_order TEXT,
  -- No display matrix is NULL; an explicit zero-degree matrix is 0.
  rotation INTEGER,
  -- The Dolby Vision configuration record, NULL without one. Compatibility
  -- id 0 (profile 5) has no HDR10 or SDR base layer to play without it.
  dv_profile INTEGER,
  dv_bl_signal_compatibility_id INTEGER,
  language TEXT,
  title TEXT,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_video_streams_movie_stream ON video_streams (movie_id, stream_index);

CREATE TABLE IF NOT EXISTS audio_streams (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  movie_id INTEGER NOT NULL,
  stream_index INTEGER NOT NULL,
  codec TEXT NOT NULL,
  codec_profile TEXT,
  bit_rate INTEGER NOT NULL,
  sample_rate INTEGER,
  channels INTEGER NOT NULL,
  channel_layout TEXT,
  language TEXT,
  title TEXT,
  is_default BOOLEAN NOT NULL DEFAULT false,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_audio_streams_movie_stream ON audio_streams (movie_id, stream_index);

CREATE TABLE IF NOT EXISTS subtitles (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  movie_id INTEGER NOT NULL,
  stream_index INTEGER NOT NULL,
  codec TEXT NOT NULL,
  language TEXT,
  title TEXT,
  is_forced BOOLEAN NOT NULL DEFAULT false,
  is_default BOOLEAN NOT NULL DEFAULT false,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS ux_subtitles_movie_stream ON subtitles (movie_id, stream_index);

-- Fingerprints cover file identity, stream properties, and the output producer.
-- Only definitive preflight verdicts are cached; transient failures are not.
CREATE TABLE IF NOT EXISTS remux_safety_verdicts (
  movie_id INTEGER NOT NULL,
  stream_index INTEGER NOT NULL,
  fingerprint TEXT NOT NULL,
  safe BOOLEAN NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (movie_id, stream_index),
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE IF NOT EXISTS chapters (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  title TEXT NOT NULL,
  start_time INTEGER NOT NULL,
  movie_id INTEGER NOT NULL,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_chapters_movie ON chapters (movie_id, start_time);

CREATE TABLE IF NOT EXISTS cast (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  movie_id INTEGER NOT NULL,
  artist_id INTEGER NOT NULL,
  character TEXT NOT NULL,
  cast_order INTEGER NOT NULL,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (artist_id) REFERENCES artist (id) ON DELETE CASCADE ON UPDATE CASCADE,
  UNIQUE (movie_id, artist_id, cast_order)
);

CREATE INDEX IF NOT EXISTS idx_cast_order ON cast (movie_id, cast_order);

CREATE TABLE IF NOT EXISTS crew (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  movie_id INTEGER NOT NULL,
  artist_id INTEGER NOT NULL,
  job TEXT NOT NULL,
  department TEXT NOT NULL,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (artist_id) REFERENCES artist (id) ON DELETE CASCADE ON UPDATE CASCADE,
  UNIQUE (movie_id, artist_id, job, department)
);

CREATE INDEX IF NOT EXISTS idx_crew_movie_department_job ON crew (movie_id, department, job);

CREATE TABLE IF NOT EXISTS movie_production_companies (
  movie_id INTEGER NOT NULL,
  production_company_id INTEGER NOT NULL,
  PRIMARY KEY (movie_id, production_company_id),
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (production_company_id) REFERENCES production_companies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE TABLE IF NOT EXISTS movie_genres (
  movie_id INTEGER NOT NULL,
  genre_id INTEGER NOT NULL,
  PRIMARY KEY (movie_id, genre_id),
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (genre_id) REFERENCES genres (id) ON DELETE CASCADE ON UPDATE CASCADE
);

-- movie_id makes the genre listings and counts covering reads of this index.
CREATE INDEX IF NOT EXISTS idx_movie_genres_genre ON movie_genres (genre_id, movie_id);

-- An extra video may be shared by catalog rows representing the same film.
CREATE TABLE IF NOT EXISTS movie_extra_videos (
  movie_id INTEGER NOT NULL,
  extra_video_id INTEGER NOT NULL,
  PRIMARY KEY (movie_id, extra_video_id),
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (extra_video_id) REFERENCES extra_videos (id) ON DELETE CASCADE ON UPDATE CASCADE
);

-- Successful scanner baselines; size remains on the catalog row. Filesystem
-- identifiers are unsigned decimal text and SHA-256 is a 32-byte blob.
CREATE TABLE IF NOT EXISTS movie_file_fingerprints (
  movie_id INTEGER PRIMARY KEY NOT NULL REFERENCES movies (id) ON DELETE CASCADE,
  mtime_ns INTEGER NOT NULL,
  ctime_ns INTEGER NOT NULL,
  device TEXT NOT NULL,
  inode TEXT NOT NULL
);

-- Pending descriptive enrichment does not invalidate usable technical media data.
-- attempts counts definitive TMDB misses; last_attempt_at (unix seconds) drives
-- the scanner's no-match backoff. A technical rescan resets both.
CREATE TABLE IF NOT EXISTS movie_tmdb_retries (
  movie_id INTEGER PRIMARY KEY NOT NULL REFERENCES movies (id) ON DELETE CASCADE,
  attempts INTEGER NOT NULL DEFAULT 0,
  last_attempt_at INTEGER
);

-- User activity

-- save_session_id and save_sequence order progress writes within a playback session.
CREATE TABLE IF NOT EXISTS movie_watch_progress (
  user_id INTEGER NOT NULL,
  movie_id INTEGER NOT NULL,
  progress_sec REAL NOT NULL DEFAULT 0,
  duration_sec REAL NOT NULL DEFAULT 0,
  watched BOOLEAN NOT NULL DEFAULT false,
  save_session_id TEXT NOT NULL DEFAULT '',
  save_sequence INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (user_id, movie_id),
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_movie_watch_progress_user_updated_at ON movie_watch_progress (user_id, updated_at DESC, movie_id)
WHERE watched = false;

CREATE INDEX IF NOT EXISTS idx_movie_watch_progress_movie ON movie_watch_progress (movie_id);

CREATE TABLE IF NOT EXISTS user_liked_tracks (
  user_id INTEGER NOT NULL,
  track_id INTEGER NOT NULL,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (user_id, track_id),
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_user_liked_tracks_track ON user_liked_tracks (track_id);

-- Ascending on purpose: the liked list orders created_at DESC, rowid DESC,
-- and a backward scan of (user_id, created_at, rowid) yields exactly that.
CREATE INDEX IF NOT EXISTS idx_user_liked_tracks_user_created ON user_liked_tracks (user_id, created_at);

CREATE TABLE IF NOT EXISTS user_liked_movies (
  user_id INTEGER NOT NULL,
  movie_id INTEGER NOT NULL,
  PRIMARY KEY (user_id, movie_id),
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_user_liked_movies_movie ON user_liked_movies (movie_id);

CREATE TABLE IF NOT EXISTS user_play_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  track_id INTEGER NOT NULL,
  played_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  duration_played INTEGER NOT NULL DEFAULT 0,
  completed BOOLEAN NOT NULL DEFAULT false,
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_user_play_history_track ON user_play_history (track_id);

-- Ascending on purpose: recently played orders played_at DESC, id DESC, and a
-- backward scan of (user_id, played_at, rowid) yields exactly that.
CREATE INDEX IF NOT EXISTS idx_user_play_history_played_at ON user_play_history (user_id, played_at);

CREATE TABLE IF NOT EXISTS user_track_stats (
  user_id INTEGER NOT NULL,
  track_id INTEGER NOT NULL,
  play_count INTEGER NOT NULL DEFAULT 0,
  total_time_played INTEGER NOT NULL DEFAULT 0,
  last_played_at TEXT,
  PRIMARY KEY (user_id, track_id),
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_user_track_stats_play_count ON user_track_stats (user_id, play_count DESC, track_id);

CREATE INDEX IF NOT EXISTS idx_user_track_stats_track ON user_track_stats (track_id);

-- Playlists

CREATE TABLE IF NOT EXISTS playlists (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  description TEXT,
  cover_image TEXT,
  is_public BOOLEAN NOT NULL DEFAULT false,
  movie_id INTEGER,
  content_type TEXT NOT NULL DEFAULT 'track',
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  CHECK (content_type IN ('movie', 'track')),
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE SET NULL ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_playlist_user_content ON playlists (user_id, content_type);

CREATE INDEX IF NOT EXISTS idx_playlists_movie ON playlists (movie_id);

CREATE TABLE IF NOT EXISTS playlist_tracks (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  playlist_id INTEGER NOT NULL,
  track_id INTEGER NOT NULL,
  position INTEGER NOT NULL,
  added_by INTEGER,
  added_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (playlist_id, track_id),
  FOREIGN KEY (playlist_id) REFERENCES playlists (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (added_by) REFERENCES users (id) ON DELETE SET NULL ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_playlist_tracks_position ON playlist_tracks (playlist_id, position);

CREATE INDEX IF NOT EXISTS idx_playlist_tracks_track ON playlist_tracks (track_id);

CREATE INDEX IF NOT EXISTS idx_playlist_tracks_added_by ON playlist_tracks (added_by);

CREATE TABLE IF NOT EXISTS playlist_movies (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  playlist_id INTEGER NOT NULL,
  movie_id INTEGER NOT NULL,
  position INTEGER NOT NULL,
  added_by INTEGER,
  added_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (playlist_id, movie_id),
  FOREIGN KEY (playlist_id) REFERENCES playlists (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (added_by) REFERENCES users (id) ON DELETE SET NULL ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_playlist_movies_position ON playlist_movies (playlist_id, position);

CREATE INDEX IF NOT EXISTS idx_playlist_movies_movie ON playlist_movies (movie_id);

CREATE INDEX IF NOT EXISTS idx_playlist_movies_added_by ON playlist_movies (added_by);

CREATE TABLE IF NOT EXISTS playlist_collaborators (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  playlist_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  can_edit BOOLEAN NOT NULL DEFAULT true,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (playlist_id, user_id),
  FOREIGN KEY (playlist_id) REFERENCES playlists (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_playlist_collaborators_user ON playlist_collaborators (user_id);

-- Watch rooms

CREATE TABLE IF NOT EXISTS watch_rooms (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  owner_user_id INTEGER NOT NULL,
  movie_id INTEGER NOT NULL,
  playback_mode TEXT NOT NULL CHECK (
    playback_mode IN ('direct', 'remux', '2160p_16mbps', '1080p_8mbps', '1080p_6mbps', '1080p_4mbps', '720p_3mbps')
  ),
  audio_track INTEGER NOT NULL DEFAULT 0 CHECK (audio_track >= 0),
  subtitle_track INTEGER CHECK (subtitle_track >= 0),
  -- Pin selected ordinals to stream identity so rescans detect reordered tracks.
  -- NULL means no stream identity was pinned.
  audio_stream_index INTEGER,
  audio_language TEXT,
  subtitle_stream_index INTEGER,
  subtitle_language TEXT,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (owner_user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (movie_id) REFERENCES movies (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_watch_rooms_owner ON watch_rooms (owner_user_id);

CREATE INDEX IF NOT EXISTS idx_watch_rooms_movie ON watch_rooms (movie_id);

CREATE TABLE IF NOT EXISTS watch_room_members (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  room_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE (room_id, user_id),
  FOREIGN KEY (room_id) REFERENCES watch_rooms (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_watch_room_members_user ON watch_room_members (user_id);

-- Notifications

-- Request-queue visibility is admin-only and enforced by handlers, not per-user targeting.
CREATE TABLE IF NOT EXISTS notifications (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  created_by_user_id INTEGER NOT NULL,
  title TEXT NOT NULL CHECK (title IN ('movie_request', 'album_request', 'track_request', 'other')),
  message TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  FOREIGN KEY (created_by_user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_notifications_created_by_user ON notifications (created_by_user_id);

-- Ascending on purpose: the queue lists created_at DESC, id DESC, and a
-- backward scan of (created_at, rowid) yields exactly that order.
CREATE INDEX IF NOT EXISTS idx_notifications_created_at ON notifications (created_at);

CREATE TABLE IF NOT EXISTS notification_reads (
  notification_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  PRIMARY KEY (notification_id, user_id),
  FOREIGN KEY (notification_id) REFERENCES notifications (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_notification_reads_user ON notification_reads (user_id);

-- Search infrastructure

-- Generations invalidate the bounded in-memory typo indexes. Seed inserts must
-- preserve existing generations when startup reapplies this schema.
CREATE TABLE IF NOT EXISTS search_vocab_generations (
  vocab_table TEXT PRIMARY KEY,
  generation INTEGER NOT NULL DEFAULT 0
);

INSERT OR IGNORE INTO search_vocab_generations (vocab_table) VALUES
  ('movies_fts_vocab'),
  ('shows_fts_vocab'),
  ('albums_fts_vocab'),
  ('musicians_fts_vocab'),
  ('tracks_search_fts_vocab');

-- External-content FTS indexes join source rows by primary key; maintenance
-- triggers synchronize searchable fields.
CREATE VIRTUAL TABLE IF NOT EXISTS movies_fts USING fts5 (
  title,
  overview,
  tag_line,
  content = 'movies',
  content_rowid = 'id',
  tokenize = 'unicode61 remove_diacritics 2'
);

CREATE VIRTUAL TABLE IF NOT EXISTS albums_fts USING fts5 (
  title,
  musician,
  content = 'albums',
  content_rowid = 'id',
  tokenize = 'unicode61 remove_diacritics 2'
);

CREATE VIRTUAL TABLE IF NOT EXISTS musicians_fts USING fts5 (
  name,
  sort_name,
  content = 'musicians',
  content_rowid = 'id',
  tokenize = 'unicode61 remove_diacritics 2'
);

-- Track search stores terms from tracks, albums, and musicians in one index.
CREATE VIRTUAL TABLE IF NOT EXISTS tracks_search_fts USING fts5 (
  title,
  album_title,
  musician_name,
  tokenize = 'unicode61 remove_diacritics 2'
);

-- Read-only term vocabularies support typo correction.
CREATE VIRTUAL TABLE IF NOT EXISTS movies_fts_vocab USING fts5vocab (movies_fts, 'row');

CREATE VIRTUAL TABLE IF NOT EXISTS albums_fts_vocab USING fts5vocab (albums_fts, 'row');

CREATE VIRTUAL TABLE IF NOT EXISTS musicians_fts_vocab USING fts5vocab (musicians_fts, 'row');

CREATE VIRTUAL TABLE IF NOT EXISTS tracks_search_fts_vocab USING fts5vocab (tracks_search_fts, 'row');

-- Maintenance triggers

-- Match-cache cleanup

CREATE TRIGGER IF NOT EXISTS music_provider_matches_album_ad
AFTER DELETE ON albums
BEGIN
  DELETE FROM music_provider_matches WHERE entity_type = 'album' AND entity_id = old.id;
END;

CREATE TRIGGER IF NOT EXISTS music_provider_matches_musician_ad
AFTER DELETE ON musicians
BEGIN
  DELETE FROM music_provider_matches WHERE entity_type = 'musician' AND entity_id = old.id;
END;

CREATE TRIGGER IF NOT EXISTS music_provider_matches_track_ad
AFTER DELETE ON tracks
BEGIN
  DELETE FROM music_provider_matches WHERE entity_type = 'track' AND entity_id = old.id;
END;

-- Search indexing
-- UPDATE triggers name only indexed inputs and fire only when one of them
-- changed: an upsert or a move names the column whatever it writes. Album and
-- musician changes also refresh denormalized track terms.

CREATE TRIGGER IF NOT EXISTS movies_ai
AFTER INSERT ON movies
BEGIN
  INSERT INTO movies_fts (rowid, title, overview, tag_line)
  VALUES (new.id, new.title, new.overview, new.tag_line);
END;

CREATE TRIGGER IF NOT EXISTS movies_ad
AFTER DELETE ON movies
BEGIN
  INSERT INTO movies_fts (movies_fts, rowid, title, overview, tag_line)
  VALUES ('delete', old.id, old.title, old.overview, old.tag_line);
END;

CREATE TRIGGER IF NOT EXISTS movies_au
AFTER UPDATE OF title, overview, tag_line ON movies
WHEN old.title IS NOT new.title OR old.overview IS NOT new.overview OR old.tag_line IS NOT new.tag_line
BEGIN
  INSERT INTO movies_fts (movies_fts, rowid, title, overview, tag_line)
  VALUES ('delete', old.id, old.title, old.overview, old.tag_line);
  INSERT INTO movies_fts (rowid, title, overview, tag_line)
  VALUES (new.id, new.title, new.overview, new.tag_line);
END;

CREATE TRIGGER IF NOT EXISTS albums_ai
AFTER INSERT ON albums
BEGIN
  INSERT INTO albums_fts (rowid, title, musician)
  VALUES (new.id, new.title, new.musician);
END;

CREATE TRIGGER IF NOT EXISTS albums_ad
AFTER DELETE ON albums
BEGIN
  INSERT INTO albums_fts (albums_fts, rowid, title, musician)
  VALUES ('delete', old.id, old.title, old.musician);
END;

CREATE TRIGGER IF NOT EXISTS albums_au
AFTER UPDATE OF title, musician ON albums
WHEN old.title IS NOT new.title OR old.musician IS NOT new.musician
BEGIN
  INSERT INTO albums_fts (albums_fts, rowid, title, musician)
  VALUES ('delete', old.id, old.title, old.musician);
  INSERT INTO albums_fts (rowid, title, musician)
  VALUES (new.id, new.title, new.musician);
END;

CREATE TRIGGER IF NOT EXISTS musicians_ai
AFTER INSERT ON musicians
BEGIN
  INSERT INTO musicians_fts (rowid, name, sort_name)
  VALUES (new.id, new.name, new.sort_name);
END;

CREATE TRIGGER IF NOT EXISTS musicians_ad
AFTER DELETE ON musicians
BEGIN
  INSERT INTO musicians_fts (musicians_fts, rowid, name, sort_name)
  VALUES ('delete', old.id, old.name, old.sort_name);
END;

CREATE TRIGGER IF NOT EXISTS musicians_au
AFTER UPDATE OF name, sort_name ON musicians
WHEN old.name IS NOT new.name OR old.sort_name IS NOT new.sort_name
BEGIN
  INSERT INTO musicians_fts (musicians_fts, rowid, name, sort_name)
  VALUES ('delete', old.id, old.name, old.sort_name);
  INSERT INTO musicians_fts (rowid, name, sort_name)
  VALUES (new.id, new.name, new.sort_name);
END;

CREATE TRIGGER IF NOT EXISTS tracks_search_ai
AFTER INSERT ON tracks
BEGIN
  INSERT INTO tracks_search_fts (rowid, title, album_title, musician_name)
  SELECT
    new.id,
    new.title,
    a.title,
    TRIM(COALESCE(m.name, '') || ' ' || COALESCE(a.musician, ''))
  FROM (SELECT 1) AS seed
  LEFT JOIN albums AS a ON a.id = new.album_id
  LEFT JOIN musicians AS m ON m.id = new.musician_id;
END;

CREATE TRIGGER IF NOT EXISTS tracks_search_ad
AFTER DELETE ON tracks
BEGIN
  DELETE FROM tracks_search_fts WHERE rowid = old.id;
END;

CREATE TRIGGER IF NOT EXISTS tracks_search_au
AFTER UPDATE OF title, album_id, musician_id ON tracks
WHEN old.title IS NOT new.title OR old.album_id IS NOT new.album_id OR old.musician_id IS NOT new.musician_id
BEGIN
  DELETE FROM tracks_search_fts WHERE rowid = old.id;
  INSERT INTO tracks_search_fts (rowid, title, album_title, musician_name)
  SELECT
    new.id,
    new.title,
    a.title,
    TRIM(COALESCE(m.name, '') || ' ' || COALESCE(a.musician, ''))
  FROM (SELECT 1) AS seed
  LEFT JOIN albums AS a ON a.id = new.album_id
  LEFT JOIN musicians AS m ON m.id = new.musician_id;
END;

CREATE TRIGGER IF NOT EXISTS tracks_search_album_au
AFTER UPDATE OF title, musician ON albums
WHEN old.title IS NOT new.title OR old.musician IS NOT new.musician
BEGIN
  DELETE FROM tracks_search_fts WHERE rowid IN (
    SELECT id FROM tracks WHERE album_id = new.id
  );
  INSERT INTO tracks_search_fts (rowid, title, album_title, musician_name)
  SELECT
    t.id,
    t.title,
    a.title,
    TRIM(COALESCE(m.name, '') || ' ' || COALESCE(a.musician, ''))
  FROM tracks AS t
  LEFT JOIN albums AS a ON a.id = t.album_id
  LEFT JOIN musicians AS m ON m.id = t.musician_id
  WHERE t.album_id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS tracks_search_musician_au
AFTER UPDATE OF name ON musicians
WHEN old.name IS NOT new.name
BEGIN
  DELETE FROM tracks_search_fts WHERE rowid IN (
    SELECT id FROM tracks WHERE musician_id = new.id
  );
  INSERT INTO tracks_search_fts (rowid, title, album_title, musician_name)
  SELECT
    t.id,
    t.title,
    a.title,
    TRIM(COALESCE(m.name, '') || ' ' || COALESCE(a.musician, ''))
  FROM tracks AS t
  LEFT JOIN albums AS a ON a.id = t.album_id
  LEFT JOIN musicians AS m ON m.id = t.musician_id
  WHERE t.musician_id = new.id;
END;

-- Search vocabulary invalidation
-- FTS and generation changes commit atomically. Only vocabularies affected
-- by searchable field changes are invalidated.

CREATE TRIGGER IF NOT EXISTS search_vocab_movies_ai
AFTER INSERT ON movies
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'movies_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_movies_ad
AFTER DELETE ON movies
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'movies_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_movies_au
AFTER UPDATE OF title, overview, tag_line ON movies
WHEN old.title IS NOT new.title OR old.overview IS NOT new.overview OR old.tag_line IS NOT new.tag_line
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'movies_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_albums_ai
AFTER INSERT ON albums
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'albums_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_albums_ad
AFTER DELETE ON albums
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'albums_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_albums_au
AFTER UPDATE OF title, musician ON albums
WHEN old.title IS NOT new.title OR old.musician IS NOT new.musician
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table IN ('albums_fts_vocab', 'tracks_search_fts_vocab');
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_musicians_ai
AFTER INSERT ON musicians
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'musicians_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_musicians_ad
AFTER DELETE ON musicians
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'musicians_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_musicians_au
AFTER UPDATE OF name, sort_name ON musicians
WHEN old.name IS NOT new.name OR old.sort_name IS NOT new.sort_name
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table IN ('musicians_fts_vocab', 'tracks_search_fts_vocab');
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_tracks_ai
AFTER INSERT ON tracks
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'tracks_search_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_tracks_ad
AFTER DELETE ON tracks
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'tracks_search_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_tracks_au
AFTER UPDATE OF title, album_id, musician_id ON tracks
WHEN old.title IS NOT new.title OR old.album_id IS NOT new.album_id OR old.musician_id IS NOT new.musician_id
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'tracks_search_fts_vocab';
END;

-- Music relationship reconciliation
-- Local relationships reflect current track contributions, including cascades.
-- Explicit UPSERT clauses remain idempotent under an outer track UPSERT conflict policy.

CREATE TRIGGER IF NOT EXISTS music_track_musicians_insert_relationships
AFTER INSERT ON track_musicians
BEGIN
  INSERT INTO musician_albums (musician_id, album_id)
  SELECT NEW.musician_id, album_id FROM tracks
  WHERE id = NEW.track_id AND album_id IS NOT NULL ON CONFLICT DO NOTHING;
  INSERT INTO musician_genres (musician_id, genre_id, source)
  SELECT NEW.musician_id, genre_id, 'local' FROM track_genres
  WHERE track_id = NEW.track_id ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER IF NOT EXISTS music_track_musicians_delete_relationships
AFTER DELETE ON track_musicians
BEGIN
  DELETE FROM musician_albums WHERE musician_id = OLD.musician_id AND NOT EXISTS (
    SELECT 1 FROM tracks t JOIN track_musicians tm ON tm.track_id = t.id
    WHERE tm.musician_id = musician_albums.musician_id AND t.album_id = musician_albums.album_id
  );
  DELETE FROM musician_genres WHERE source = 'local' AND musician_id = OLD.musician_id AND NOT EXISTS (
    SELECT 1 FROM track_musicians tm JOIN track_genres tg ON tg.track_id = tm.track_id
    WHERE tm.musician_id = musician_genres.musician_id AND tg.genre_id = musician_genres.genre_id
  );
END;

CREATE TRIGGER IF NOT EXISTS music_track_genres_insert_relationships
AFTER INSERT ON track_genres
BEGIN
  INSERT INTO musician_genres (musician_id, genre_id, source)
  SELECT musician_id, NEW.genre_id, 'local' FROM track_musicians
  WHERE track_id = NEW.track_id ON CONFLICT DO NOTHING;
  INSERT INTO album_genres (album_id, genre_id, source)
  SELECT album_id, NEW.genre_id, 'local' FROM tracks
  WHERE id = NEW.track_id AND album_id IS NOT NULL ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER IF NOT EXISTS music_track_genres_delete_relationships
AFTER DELETE ON track_genres
BEGIN
  DELETE FROM musician_genres WHERE source = 'local' AND genre_id = OLD.genre_id
  AND musician_id IN (SELECT musician_id FROM track_musicians WHERE track_id = OLD.track_id)
  AND NOT EXISTS (
    SELECT 1 FROM track_musicians tm JOIN track_genres tg ON tg.track_id = tm.track_id
    WHERE tm.musician_id = musician_genres.musician_id AND tg.genre_id = musician_genres.genre_id
  );
  DELETE FROM album_genres WHERE source = 'local' AND genre_id = OLD.genre_id
  AND album_id = (SELECT album_id FROM tracks WHERE id = OLD.track_id)
  AND NOT EXISTS (
    SELECT 1 FROM tracks t JOIN track_genres tg ON tg.track_id = t.id
    WHERE t.album_id = album_genres.album_id AND tg.genre_id = album_genres.genre_id
  );
END;

CREATE TRIGGER IF NOT EXISTS music_tracks_update_relationships
AFTER UPDATE OF album_id ON tracks WHEN OLD.album_id IS NOT NEW.album_id
BEGIN
  DELETE FROM musician_albums WHERE album_id = OLD.album_id
  AND musician_id IN (SELECT musician_id FROM track_musicians WHERE track_id = OLD.id)
  AND NOT EXISTS (
    SELECT 1 FROM tracks t JOIN track_musicians tm ON tm.track_id = t.id
    WHERE tm.musician_id = musician_albums.musician_id AND t.album_id = musician_albums.album_id
  );
  INSERT INTO musician_albums (musician_id, album_id)
  SELECT musician_id, NEW.album_id FROM track_musicians
  WHERE track_id = NEW.id AND NEW.album_id IS NOT NULL ON CONFLICT DO NOTHING;
  DELETE FROM album_genres WHERE source = 'local' AND album_id = OLD.album_id AND NOT EXISTS (
    SELECT 1 FROM tracks t JOIN track_genres tg ON tg.track_id = t.id
    WHERE t.album_id = album_genres.album_id AND tg.genre_id = album_genres.genre_id
  );
  INSERT INTO album_genres (album_id, genre_id, source)
  SELECT NEW.album_id, genre_id, 'local' FROM track_genres
  WHERE track_id = NEW.id AND NEW.album_id IS NOT NULL ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER IF NOT EXISTS music_tracks_delete_album_genres
AFTER DELETE ON tracks
BEGIN
  DELETE FROM album_genres WHERE source = 'local' AND album_id = OLD.album_id AND NOT EXISTS (
    SELECT 1 FROM tracks t JOIN track_genres tg ON tg.track_id = t.id
    WHERE t.album_id = album_genres.album_id AND tg.genre_id = album_genres.genre_id
  );
END;

-- Album deletion cascades away track contributions. Select surviving sort
-- votes first so only artists credited on the deleted album are updated.
CREATE TRIGGER IF NOT EXISTS music_album_delete_artist_sorts
BEFORE DELETE ON albums
BEGIN
  UPDATE musicians SET sort_name = COALESCE((
    SELECT vote FROM (
      SELECT MIN(m.sort_name COLLATE BINARY) AS vote
      FROM music_credit_metadata m JOIN tracks t ON t.id = m.track_id
      WHERE m.musician_id = musicians.id AND m.sort_name <> '' AND t.album_id IS NOT OLD.id
      GROUP BY m.track_id
    ) GROUP BY vote ORDER BY COUNT(*) DESC, vote COLLATE BINARY LIMIT 1
  ), name)
  WHERE id IN (SELECT tm.musician_id FROM track_musicians tm JOIN tracks t ON t.id = tm.track_id WHERE t.album_id = OLD.id)
  AND sort_name IS NOT COALESCE((
    SELECT vote FROM (
      SELECT MIN(m.sort_name COLLATE BINARY) AS vote
      FROM music_credit_metadata m JOIN tracks t ON t.id = m.track_id
      WHERE m.musician_id = musicians.id AND m.sort_name <> '' AND t.album_id IS NOT OLD.id
      GROUP BY m.track_id
    ) GROUP BY vote ORDER BY COUNT(*) DESC, vote COLLATE BINARY LIMIT 1
  ), name);
END;

-- Album deletion cascades away the MusicBrainz id votes of its tracks' credits
-- too: the artists credited on it vote again without them, as
-- ReconcileMusicArtistMusicBrainzID does, a fixed MusicBrainz match first.
CREATE TRIGGER IF NOT EXISTS music_album_delete_artist_ids
BEFORE DELETE ON albums
BEGIN
  UPDATE musicians SET musicbrainz_id = COALESCE(
    (SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id = musicians.id AND musicians.match_locked = 'musicbrainz'),
    (SELECT c.musicbrainz_id FROM music_credit_ids c JOIN tracks t ON t.id = c.track_id
      WHERE c.musician_id = musicians.id AND t.album_id IS NOT OLD.id
      GROUP BY c.musicbrainz_id ORDER BY COUNT(*) DESC, c.musicbrainz_id LIMIT 1),
    (SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id = musicians.id)
  ), updated_at = CURRENT_TIMESTAMP
  WHERE id IN (SELECT tm.musician_id FROM track_musicians tm JOIN tracks t ON t.id = tm.track_id WHERE t.album_id = OLD.id)
  AND musicbrainz_id IS NOT COALESCE(
    (SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id = musicians.id AND musicians.match_locked = 'musicbrainz'),
    (SELECT c.musicbrainz_id FROM music_credit_ids c JOIN tracks t ON t.id = c.track_id
      WHERE c.musician_id = musicians.id AND t.album_id IS NOT OLD.id
      GROUP BY c.musicbrainz_id ORDER BY COUNT(*) DESC, c.musicbrainz_id LIMIT 1),
    (SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id = musicians.id)
  );
END;

-- TV catalog: directories own shows; physical files own technical metadata.
CREATE TABLE IF NOT EXISTS shows (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 directory_path TEXT NOT NULL UNIQUE,
 local_name TEXT NOT NULL,
 premiere_year INTEGER,
 name TEXT NOT NULL,
 tmdb_id INTEGER,
 imdb_id TEXT,
 original_name TEXT,
 overview TEXT,
 tagline TEXT,
 language TEXT,
 origin_countries TEXT,
 first_air_date TEXT,
 last_air_date TEXT,
 status TEXT,
 type TEXT,
 adult BOOLEAN NOT NULL DEFAULT false,
 poster_path TEXT,
 poster_path_source TEXT,
 backdrop_path TEXT,
 backdrop_path_source TEXT,
 homepage TEXT,
 vote_average REAL,
 vote_count INTEGER,
 popularity REAL,
 certification TEXT,
 tmdb_season_count INTEGER,
 tmdb_episode_count INTEGER,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
-- Keep this expression and tie-breaker aligned with GetShowsLibraryAsc/Desc.
CREATE INDEX IF NOT EXISTS idx_shows_name ON shows (LOWER(name), id);
-- Ascending on purpose: GetLatestShows reads it backwards, which yields
-- created_at DESC, id DESC - exactly its ORDER BY.
CREATE INDEX IF NOT EXISTS idx_shows_created_at ON shows (created_at);

-- Show search infrastructure
-- This mirrors the movies index in the Search infrastructure section above but
-- lives here because CREATE TRIGGER ... ON shows resolves the table at creation
-- time, and the schema is applied top to bottom. Its vocabulary generation row
-- is seeded with the others up there.

CREATE VIRTUAL TABLE IF NOT EXISTS shows_fts USING fts5 (
  name,
  overview,
  tagline,
  content = 'shows',
  content_rowid = 'id',
  tokenize = 'unicode61 remove_diacritics 2'
);

CREATE VIRTUAL TABLE IF NOT EXISTS shows_fts_vocab USING fts5vocab (shows_fts, 'row');

CREATE TRIGGER IF NOT EXISTS shows_ai
AFTER INSERT ON shows
BEGIN
  INSERT INTO shows_fts (rowid, name, overview, tagline)
  VALUES (new.id, new.name, new.overview, new.tagline);
END;

CREATE TRIGGER IF NOT EXISTS shows_ad
AFTER DELETE ON shows
BEGIN
  INSERT INTO shows_fts (shows_fts, rowid, name, overview, tagline)
  VALUES ('delete', old.id, old.name, old.overview, old.tagline);
END;

CREATE TRIGGER IF NOT EXISTS shows_au
AFTER UPDATE OF name, overview, tagline ON shows
WHEN old.name IS NOT new.name OR old.overview IS NOT new.overview OR old.tagline IS NOT new.tagline
BEGIN
  INSERT INTO shows_fts (shows_fts, rowid, name, overview, tagline)
  VALUES ('delete', old.id, old.name, old.overview, old.tagline);
  INSERT INTO shows_fts (rowid, name, overview, tagline)
  VALUES (new.id, new.name, new.overview, new.tagline);
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_shows_ai
AFTER INSERT ON shows
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'shows_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_shows_ad
AFTER DELETE ON shows
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'shows_fts_vocab';
END;

CREATE TRIGGER IF NOT EXISTS search_vocab_shows_au
AFTER UPDATE OF name, overview, tagline ON shows
WHEN old.name IS NOT new.name OR old.overview IS NOT new.overview OR old.tagline IS NOT new.tagline
BEGIN
  UPDATE search_vocab_generations
  SET generation = generation + 1
  WHERE vocab_table = 'shows_fts_vocab';
END;

-- attempts counts definitive TMDB misses; last_attempt_at (unix seconds) drives
-- the miss backoff shared with movies.
CREATE TABLE IF NOT EXISTS show_tmdb_retries (
 show_id INTEGER PRIMARY KEY NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 attempts INTEGER NOT NULL DEFAULT 0,
 last_attempt_at INTEGER
);
CREATE TABLE IF NOT EXISTS show_seasons (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 season_number INTEGER NOT NULL CHECK (season_number >= 0),
 name TEXT NOT NULL,
 tmdb_id INTEGER,
 overview TEXT,
 air_date TEXT,
 poster_path TEXT,
 poster_path_source TEXT,
 vote_average REAL,
 tmdb_episode_count INTEGER,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 UNIQUE (show_id, season_number)
);
CREATE TABLE IF NOT EXISTS show_season_tmdb_retries (season_id INTEGER PRIMARY KEY NOT NULL REFERENCES show_seasons(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS show_episodes (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 season_id INTEGER NOT NULL REFERENCES show_seasons(id) ON DELETE CASCADE,
 episode_number INTEGER NOT NULL CHECK (episode_number > 0),
 name TEXT NOT NULL,
 tmdb_id INTEGER,
 overview TEXT,
 air_date TEXT,
 still_path TEXT,
 still_path_source TEXT,
 production_code TEXT,
 tmdb_runtime INTEGER,
 vote_average REAL,
 vote_count INTEGER,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 UNIQUE (season_id, episode_number),
 UNIQUE (id, season_id)
);
CREATE TABLE IF NOT EXISTS show_episode_tmdb_retries (episode_id INTEGER PRIMARY KEY NOT NULL REFERENCES show_episodes(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS show_files (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 season_id INTEGER NOT NULL REFERENCES show_seasons(id) ON DELETE CASCADE,
 file_path TEXT NOT NULL UNIQUE,
 file_name TEXT NOT NULL,
 size INTEGER NOT NULL,
 container TEXT NOT NULL CHECK (container IN ('mkv', 'mp4', 'avi', 'mov', 'm4v', 'webm')),
 mime_type TEXT NOT NULL,
 duration REAL,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 UNIQUE (id, season_id)
);
CREATE INDEX IF NOT EXISTS idx_show_files_season ON show_files(season_id);
CREATE TABLE IF NOT EXISTS show_episode_files (
 episode_id INTEGER NOT NULL,
 file_id INTEGER NOT NULL,
 season_id INTEGER NOT NULL,
 episode_order INTEGER NOT NULL CHECK (episode_order >= 0),
 PRIMARY KEY (episode_id, file_id),
 UNIQUE (file_id, episode_order),
 FOREIGN KEY (episode_id, season_id) REFERENCES show_episodes(id, season_id) ON DELETE CASCADE,
 FOREIGN KEY (file_id, season_id) REFERENCES show_files(id, season_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_show_episode_files_file_season ON show_episode_files(file_id, season_id);
CREATE INDEX IF NOT EXISTS idx_show_episode_files_episode_season ON show_episode_files(episode_id, season_id);
CREATE TABLE IF NOT EXISTS show_file_fingerprints (
 file_id INTEGER PRIMARY KEY NOT NULL REFERENCES show_files(id) ON DELETE CASCADE,
 mtime_ns INTEGER NOT NULL,
 ctime_ns INTEGER NOT NULL,
 device TEXT NOT NULL,
 inode TEXT NOT NULL
);
CREATE TABLE
  IF NOT EXISTS show_video_streams (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    file_id INTEGER NOT NULL,
    stream_index INTEGER NOT NULL,
    codec TEXT NOT NULL,
    codec_profile TEXT,
    codec_level INTEGER,
    bit_rate INTEGER NOT NULL,
    width INTEGER NOT NULL,
    height INTEGER NOT NULL,
    coded_width INTEGER,
    coded_height INTEGER,
    aspect_ratio TEXT,
    frame_rate REAL NOT NULL,
    avg_frame_rate TEXT,
    bit_depth INTEGER,
    pixel_format TEXT,
    color_range TEXT,
    color_space TEXT,
    color_primaries TEXT,
    color_transfer TEXT,
    field_order TEXT,
    -- Display-matrix rotation in degrees; NULL when the stream has no
    -- display matrix (an explicit 0-degree matrix persists as 0).
    rotation INTEGER,
    -- Dolby Vision configuration record, as in video_streams.
    dv_profile INTEGER,
    dv_bl_signal_compatibility_id INTEGER,
    language TEXT,
    title TEXT,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (file_id) REFERENCES show_files (id) ON DELETE CASCADE ON UPDATE CASCADE
  );
CREATE UNIQUE INDEX IF NOT EXISTS ux_show_video_streams_file_stream ON show_video_streams(file_id, stream_index);
CREATE TABLE
  IF NOT EXISTS show_audio_streams (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    file_id INTEGER NOT NULL,
    stream_index INTEGER NOT NULL,
    codec TEXT NOT NULL,
    codec_profile TEXT,
    bit_rate INTEGER NOT NULL,
    sample_rate INTEGER,
    channels INTEGER NOT NULL,
    channel_layout TEXT,
    language TEXT,
    title TEXT,
    is_default BOOLEAN NOT NULL DEFAULT false,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (file_id) REFERENCES show_files (id) ON DELETE CASCADE ON UPDATE CASCADE
  );
CREATE UNIQUE INDEX IF NOT EXISTS ux_show_audio_streams_file_stream ON show_audio_streams(file_id, stream_index);
CREATE TABLE
  IF NOT EXISTS show_subtitles (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    file_id INTEGER NOT NULL,
    stream_index INTEGER NOT NULL,
    codec TEXT NOT NULL,
    language TEXT,
    title TEXT,
    is_forced BOOLEAN NOT NULL DEFAULT false,
    is_default BOOLEAN NOT NULL DEFAULT false,
    created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (file_id) REFERENCES show_files (id) ON DELETE CASCADE ON UPDATE CASCADE
  );
CREATE UNIQUE INDEX IF NOT EXISTS ux_show_subtitles_file_stream ON show_subtitles(file_id, stream_index);
CREATE TABLE
  IF NOT EXISTS show_chapters (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    title TEXT NOT NULL,
    start_time INTEGER NOT NULL,
    file_id INTEGER NOT NULL,
    FOREIGN KEY (file_id) REFERENCES show_files (id) ON DELETE CASCADE ON UPDATE CASCADE
  );
CREATE INDEX IF NOT EXISTS idx_show_chapters_file ON show_chapters(file_id, start_time);
-- Per-file playback cache for TV. One show_files row can back several
-- episodes, so it keys on the physical file, exactly as its movie twin keys on
-- the movie row. Same fingerprint rules as remux_safety_verdicts above.
CREATE TABLE IF NOT EXISTS show_remux_safety_verdicts (
  file_id INTEGER NOT NULL,
  stream_index INTEGER NOT NULL,
  fingerprint TEXT NOT NULL,
  safe BOOLEAN NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (file_id, stream_index),
  FOREIGN KEY (file_id) REFERENCES show_files (id) ON DELETE CASCADE ON UPDATE CASCADE
);
-- Watch progress is per logical episode, not per file: two episodes in one
-- combined file keep separate positions. Same write-ordering columns as
-- movie_watch_progress.
CREATE TABLE IF NOT EXISTS show_episode_watch_progress (
  user_id INTEGER NOT NULL,
  episode_id INTEGER NOT NULL,
  progress_sec REAL NOT NULL DEFAULT 0,
  duration_sec REAL NOT NULL DEFAULT 0,
  watched BOOLEAN NOT NULL DEFAULT false,
  save_session_id TEXT NOT NULL DEFAULT '',
  save_sequence INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (user_id, episode_id),
  FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE ON UPDATE CASCADE,
  FOREIGN KEY (episode_id) REFERENCES show_episodes (id) ON DELETE CASCADE ON UPDATE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_show_episode_watch_progress_user_updated_at ON show_episode_watch_progress (user_id, updated_at DESC)
WHERE watched = false;
CREATE INDEX IF NOT EXISTS idx_show_episode_watch_progress_episode ON show_episode_watch_progress (episode_id);
CREATE TABLE IF NOT EXISTS networks (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 tmdb_id INTEGER NOT NULL UNIQUE,
 name TEXT NOT NULL,
 logo TEXT,
 logo_source TEXT,
 country TEXT
);
CREATE TABLE IF NOT EXISTS show_cast (
 show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 artist_id INTEGER NOT NULL REFERENCES artist(id),
 character TEXT NOT NULL,
 cast_order INTEGER NOT NULL,
 credit_id TEXT NOT NULL,
 episode_count INTEGER NOT NULL,
 PRIMARY KEY (show_id, artist_id, character, credit_id)
);
-- Billing order for GetCastByShowID, so its 100-row cap can stop early.
-- Artist-first indexes below also support reverse person filmography queries.
CREATE INDEX IF NOT EXISTS idx_show_cast_order ON show_cast (show_id, cast_order);
CREATE TABLE IF NOT EXISTS show_crew (
 show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 artist_id INTEGER NOT NULL REFERENCES artist(id),
 department TEXT NOT NULL,
 job TEXT NOT NULL,
 credit_id TEXT NOT NULL,
 episode_count INTEGER NOT NULL,
 PRIMARY KEY (show_id, artist_id, department, job, credit_id)
);
CREATE INDEX IF NOT EXISTS idx_show_crew_show_department_job ON show_crew (show_id, department, job);
CREATE TABLE IF NOT EXISTS show_genres (
 show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 genre_id INTEGER NOT NULL REFERENCES genres(id),
 PRIMARY KEY (show_id, genre_id)
);
CREATE INDEX IF NOT EXISTS idx_show_genres_genre_id ON show_genres(genre_id, show_id);
CREATE TABLE IF NOT EXISTS show_production_companies (
 show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 production_company_id INTEGER NOT NULL REFERENCES production_companies(id),
 PRIMARY KEY (show_id, production_company_id)
);
CREATE TABLE IF NOT EXISTS show_networks (
 show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 network_id INTEGER NOT NULL REFERENCES networks(id),
 PRIMARY KEY (show_id, network_id)
);
CREATE TABLE IF NOT EXISTS show_creators (
 show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 artist_id INTEGER NOT NULL REFERENCES artist(id),
 PRIMARY KEY (show_id, artist_id)
);
CREATE TABLE IF NOT EXISTS show_extra_videos (
 show_id INTEGER NOT NULL REFERENCES shows(id) ON DELETE CASCADE,
 extra_video_id INTEGER NOT NULL REFERENCES extra_videos(id),
 PRIMARY KEY (show_id, extra_video_id)
);
CREATE TABLE IF NOT EXISTS show_season_cast (
 season_id INTEGER NOT NULL REFERENCES show_seasons(id) ON DELETE CASCADE,
 artist_id INTEGER NOT NULL REFERENCES artist(id),
 character TEXT NOT NULL,
 cast_order INTEGER NOT NULL,
 credit_id TEXT NOT NULL,
 episode_count INTEGER NOT NULL,
 PRIMARY KEY (season_id, artist_id, character, credit_id)
);
CREATE TABLE IF NOT EXISTS show_season_crew (
 season_id INTEGER NOT NULL REFERENCES show_seasons(id) ON DELETE CASCADE,
 artist_id INTEGER NOT NULL REFERENCES artist(id),
 department TEXT NOT NULL,
 job TEXT NOT NULL,
 credit_id TEXT NOT NULL,
 episode_count INTEGER NOT NULL,
 PRIMARY KEY (season_id, artist_id, department, job, credit_id)
);
CREATE TABLE IF NOT EXISTS show_season_extra_videos (
 season_id INTEGER NOT NULL REFERENCES show_seasons(id) ON DELETE CASCADE,
 extra_video_id INTEGER NOT NULL REFERENCES extra_videos(id),
 PRIMARY KEY (season_id, extra_video_id)
);
CREATE TABLE IF NOT EXISTS show_episode_crew (
 episode_id INTEGER NOT NULL REFERENCES show_episodes(id) ON DELETE CASCADE,
 artist_id INTEGER NOT NULL REFERENCES artist(id),
 department TEXT NOT NULL,
 job TEXT NOT NULL,
 credit_id TEXT NOT NULL,
 episode_count INTEGER NOT NULL,
 PRIMARY KEY (episode_id, artist_id, department, job, credit_id)
);
CREATE TABLE IF NOT EXISTS show_episode_guest_cast (
 episode_id INTEGER NOT NULL REFERENCES show_episodes(id) ON DELETE CASCADE,
 artist_id INTEGER NOT NULL REFERENCES artist(id),
 character TEXT NOT NULL,
 cast_order INTEGER NOT NULL,
 credit_id TEXT NOT NULL,
 episode_count INTEGER NOT NULL,
 PRIMARY KEY (episode_id, artist_id, character, credit_id)
);

-- Reverse person credits, including appearances below the aggregate show level.
CREATE INDEX IF NOT EXISTS idx_cast_artist ON cast (artist_id, movie_id);
CREATE INDEX IF NOT EXISTS idx_crew_artist ON crew (artist_id, movie_id);
CREATE INDEX IF NOT EXISTS idx_show_cast_artist ON show_cast (artist_id, show_id);
CREATE INDEX IF NOT EXISTS idx_show_crew_artist ON show_crew (artist_id, show_id);
CREATE INDEX IF NOT EXISTS idx_show_creators_artist ON show_creators (artist_id, show_id);
CREATE INDEX IF NOT EXISTS idx_show_season_cast_artist ON show_season_cast (artist_id, season_id);
CREATE INDEX IF NOT EXISTS idx_show_season_crew_artist ON show_season_crew (artist_id, season_id);
CREATE INDEX IF NOT EXISTS idx_show_episode_crew_artist ON show_episode_crew (artist_id, episode_id);
CREATE INDEX IF NOT EXISTS idx_show_episode_guest_cast_artist ON show_episode_guest_cast (artist_id, episode_id);
CREATE INDEX IF NOT EXISTS idx_shows_tmdb_id ON shows (tmdb_id);

-- The mount points found beneath each library root, relative to it ("." is
-- the root itself), by path: device numbers follow probe order and change
-- across boots. A walk the server starts on its own keeps the missing files
-- beneath a recorded mount point that is not mounted, which leaves an empty,
-- readable directory rather than deleted files.
CREATE TABLE IF NOT EXISTS library_mount_points (
 root TEXT NOT NULL,
 mount_point TEXT NOT NULL,
 PRIMARY KEY (root, mount_point)
) WITHOUT ROWID;

-- Library artwork. Each image column holds the value the API returns, and its
-- _source column the provider reference (a TMDB path, or a Spotify, Apple,
-- Cover Art Archive, TheAudioDB or fanart.tv
-- URL) that the scanners and the movie editor write. A new source becomes the
-- returned value; writing the same source again keeps a downloaded copy that
-- replaced it, an /api/static/... URL. The triggers leave updated_at alone,
-- since movie playback fingerprints include it.
-- The static directory the artwork copies the image columns point at were made
-- in, one row at most. Files a pass finds in any other directory may have been
-- made from sources that changed since, so it starts that directory afresh.
CREATE TABLE IF NOT EXISTS artwork_state (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  static_dir TEXT NOT NULL
);

CREATE TRIGGER IF NOT EXISTS movies_artwork_ai
AFTER INSERT ON movies
WHEN new.poster_path_source IS NOT NULL OR new.backdrop_path_source IS NOT NULL
BEGIN
  UPDATE movies SET poster_path = new.poster_path_source, backdrop_path = new.backdrop_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS movies_poster_artwork_au
AFTER UPDATE OF poster_path_source ON movies
WHEN new.poster_path_source IS NOT old.poster_path_source
BEGIN
  UPDATE movies SET poster_path = new.poster_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS movies_backdrop_artwork_au
AFTER UPDATE OF backdrop_path_source ON movies
WHEN new.backdrop_path_source IS NOT old.backdrop_path_source
BEGIN
  UPDATE movies SET backdrop_path = new.backdrop_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS artist_artwork_ai
AFTER INSERT ON artist
WHEN new.profile_source IS NOT NULL
BEGIN
  UPDATE artist SET profile = new.profile_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS artist_artwork_au
AFTER UPDATE OF profile_source ON artist
WHEN new.profile_source IS NOT old.profile_source
BEGIN
  UPDATE artist SET profile = new.profile_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS shows_artwork_ai
AFTER INSERT ON shows
WHEN new.poster_path_source IS NOT NULL OR new.backdrop_path_source IS NOT NULL
BEGIN
  UPDATE shows SET poster_path = new.poster_path_source, backdrop_path = new.backdrop_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS shows_poster_artwork_au
AFTER UPDATE OF poster_path_source ON shows
WHEN new.poster_path_source IS NOT old.poster_path_source
BEGIN
  UPDATE shows SET poster_path = new.poster_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS shows_backdrop_artwork_au
AFTER UPDATE OF backdrop_path_source ON shows
WHEN new.backdrop_path_source IS NOT old.backdrop_path_source
BEGIN
  UPDATE shows SET backdrop_path = new.backdrop_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS show_seasons_artwork_ai
AFTER INSERT ON show_seasons
WHEN new.poster_path_source IS NOT NULL
BEGIN
  UPDATE show_seasons SET poster_path = new.poster_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS show_seasons_artwork_au
AFTER UPDATE OF poster_path_source ON show_seasons
WHEN new.poster_path_source IS NOT old.poster_path_source
BEGIN
  UPDATE show_seasons SET poster_path = new.poster_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS show_episodes_artwork_ai
AFTER INSERT ON show_episodes
WHEN new.still_path_source IS NOT NULL
BEGIN
  UPDATE show_episodes SET still_path = new.still_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS show_episodes_artwork_au
AFTER UPDATE OF still_path_source ON show_episodes
WHEN new.still_path_source IS NOT old.still_path_source
BEGIN
  UPDATE show_episodes SET still_path = new.still_path_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS networks_artwork_ai
AFTER INSERT ON networks
WHEN new.logo_source IS NOT NULL
BEGIN
  UPDATE networks SET logo = new.logo_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS networks_artwork_au
AFTER UPDATE OF logo_source ON networks
WHEN new.logo_source IS NOT old.logo_source
BEGIN
  UPDATE networks SET logo = new.logo_source WHERE id = new.id;
END;

-- An album's own art wins over its provider's.
CREATE TRIGGER IF NOT EXISTS albums_artwork_ai
AFTER INSERT ON albums
WHEN COALESCE(new.cover_local, new.cover_source) IS NOT NULL
BEGIN
  UPDATE albums SET cover = COALESCE(new.cover_local, new.cover_source) WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS albums_artwork_au
AFTER UPDATE OF cover_source, cover_local ON albums
WHEN new.cover_source IS NOT old.cover_source OR new.cover_local IS NOT old.cover_local
BEGIN
  UPDATE albums SET cover = COALESCE(new.cover_local, new.cover_source) WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS musicians_artwork_ai
AFTER INSERT ON musicians
WHEN new.thumb_source IS NOT NULL OR new.fanart_source IS NOT NULL
BEGIN
  UPDATE musicians SET thumb = new.thumb_source, fanart = new.fanart_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS musicians_artwork_au
AFTER UPDATE OF thumb_source ON musicians
WHEN new.thumb_source IS NOT old.thumb_source
BEGIN
  UPDATE musicians SET thumb = new.thumb_source WHERE id = new.id;
END;

CREATE TRIGGER IF NOT EXISTS musicians_fanart_artwork_au
AFTER UPDATE OF fanart_source ON musicians
WHEN new.fanart_source IS NOT old.fanart_source
BEGIN
  UPDATE musicians SET fanart = new.fanart_source WHERE id = new.id;
END;

-- A copy lives in the folder of its row's provider ID, so a new ID returns
-- the source again, as a new source does: the artwork pass after a run of
-- changes lists only the rows whose ID names a folder it touches, and would
-- take a copy the row still pointed at in its old folder for an orphan.
CREATE TRIGGER IF NOT EXISTS movies_artwork_key_au
AFTER UPDATE OF tmdb_id ON movies
WHEN new.tmdb_id IS NOT old.tmdb_id
BEGIN
  UPDATE movies SET poster_path = poster_path_source WHERE id = new.id AND poster_path LIKE '/api/static/%';
  UPDATE movies SET backdrop_path = backdrop_path_source WHERE id = new.id AND backdrop_path LIKE '/api/static/%';
END;

CREATE TRIGGER IF NOT EXISTS artist_artwork_key_au
AFTER UPDATE OF tmdb_id ON artist
WHEN new.tmdb_id IS NOT old.tmdb_id
BEGIN
  UPDATE artist SET profile = profile_source WHERE id = new.id AND profile LIKE '/api/static/%';
END;

-- Seasons and episodes share their show's folder.
CREATE TRIGGER IF NOT EXISTS shows_artwork_key_au
AFTER UPDATE OF tmdb_id ON shows
WHEN new.tmdb_id IS NOT old.tmdb_id
BEGIN
  UPDATE shows SET poster_path = poster_path_source WHERE id = new.id AND poster_path LIKE '/api/static/%';
  UPDATE shows SET backdrop_path = backdrop_path_source WHERE id = new.id AND backdrop_path LIKE '/api/static/%';
  UPDATE show_seasons SET poster_path = poster_path_source WHERE show_id = new.id AND poster_path LIKE '/api/static/%';
  UPDATE show_episodes SET still_path = still_path_source
  WHERE season_id IN (SELECT id FROM show_seasons WHERE show_id = new.id) AND still_path LIKE '/api/static/%';
END;

CREATE TRIGGER IF NOT EXISTS networks_artwork_key_au
AFTER UPDATE OF tmdb_id ON networks
WHEN new.tmdb_id IS NOT old.tmdb_id
BEGIN
  UPDATE networks SET logo = logo_source WHERE id = new.id AND logo LIKE '/api/static/%';
END;

-- An album's folder is its Spotify ID, else its Apple ID, else its
-- MusicBrainz release group, an empty ID naming none (providerKey in
-- internal/artwork, and SetAlbumCoverArtwork). Only a change of that folder
-- sends a copy back to its source: a release group found for an album Spotify
-- names keeps its copy. Its own art lives in a folder of its own and stays.
CREATE TRIGGER IF NOT EXISTS albums_artwork_key_au
AFTER UPDATE OF spotify_id, apple_id, musicbrainz_release_group_id ON albums
WHEN COALESCE(NULLIF(new.spotify_id, ''), CAST(new.apple_id AS TEXT), NULLIF(new.musicbrainz_release_group_id, ''))
  IS NOT COALESCE(NULLIF(old.spotify_id, ''), CAST(old.apple_id AS TEXT), NULLIF(old.musicbrainz_release_group_id, ''))
BEGIN
  UPDATE albums SET cover = cover_source WHERE id = new.id AND cover_local IS NULL AND cover LIKE '/api/static/%';
END;

-- A musician's folder is its Spotify ID, else its MusicBrainz artist, as
-- albums_artwork_key_au reads it.
CREATE TRIGGER IF NOT EXISTS musicians_artwork_key_au
AFTER UPDATE OF spotify_id, musicbrainz_id ON musicians
WHEN COALESCE(NULLIF(new.spotify_id, ''), NULLIF(new.musicbrainz_id, ''))
  IS NOT COALESCE(NULLIF(old.spotify_id, ''), NULLIF(old.musicbrainz_id, ''))
BEGIN
  UPDATE musicians SET thumb = thumb_source WHERE id = new.id AND thumb LIKE '/api/static/%';
  UPDATE musicians SET fanart = fanart_source WHERE id = new.id AND fanart LIKE '/api/static/%';
END;

-- The image columns that still return their source: new rows and sources, and
-- images that failed or stay remote. With downloads on they are few, so the
-- artwork pass after a run of watcher-detected changes finds them without
-- reading the tables. The ListPending*Artwork queries name these indexes and
-- repeat their WHERE clauses term for term: SQLite uses a partial index only
-- for a query that contains its terms, and refuses to prepare one that names
-- it otherwise.
CREATE INDEX IF NOT EXISTS idx_movies_artwork_pending ON movies (id)
WHERE (poster_path_source IS NOT NULL AND poster_path IS poster_path_source)
   OR (backdrop_path_source IS NOT NULL AND backdrop_path IS backdrop_path_source);

CREATE INDEX IF NOT EXISTS idx_artist_artwork_pending ON artist (id)
WHERE profile_source IS NOT NULL AND profile IS profile_source;

CREATE INDEX IF NOT EXISTS idx_shows_artwork_pending ON shows (id)
WHERE (poster_path_source IS NOT NULL AND poster_path IS poster_path_source)
   OR (backdrop_path_source IS NOT NULL AND backdrop_path IS backdrop_path_source);

CREATE INDEX IF NOT EXISTS idx_show_seasons_artwork_pending ON show_seasons (id)
WHERE poster_path_source IS NOT NULL AND poster_path IS poster_path_source;

CREATE INDEX IF NOT EXISTS idx_show_episodes_artwork_pending ON show_episodes (id)
WHERE still_path_source IS NOT NULL AND still_path IS still_path_source;

CREATE INDEX IF NOT EXISTS idx_networks_artwork_pending ON networks (id)
WHERE logo_source IS NOT NULL AND logo IS logo_source;

CREATE INDEX IF NOT EXISTS idx_albums_artwork_pending ON albums (id)
WHERE cover_source IS NOT NULL AND cover IS cover_source;

CREATE INDEX IF NOT EXISTS idx_musicians_artwork_pending ON musicians (id)
WHERE (thumb_source IS NOT NULL AND thumb IS thumb_source)
   OR (fanart_source IS NOT NULL AND fanart IS fanart_source);
