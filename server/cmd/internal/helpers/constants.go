package helpers

import "time"

const (
	HARDWARE_ACCELERATION_DEVICE_CPU    = "cpu"
	HARDWARE_ACCELERATION_DEVICE_APPLE  = "apple"
	HARDWARE_ACCELERATION_DEVICE_NVIDIA = "nvidia"
	HARDWARE_ACCELERATION_DEVICE_INTEL  = "intel"
)

const PROVIDER_HTTP_TIMEOUT = 10 * time.Second

const (
	HLS_SEGMENT_TIME_SEC = 4 // segment duration in seconds for fMP4 HLS

	HLS_REMUX_PREVALIDATE_SEGMENTS = 4

	// The web and TV clients start a session this long before the position they
	// play from.
	HLS_RESUME_REWIND_SEC = 10
)

const (
	HLS_INIT_FILENAME           = "init.mp4"
	HLS_PLAYLIST_FILENAME       = "playlist.m3u8"
	HLS_SEGMENT_FILENAME_PREFIX = "segment_"
	HLS_SEGMENT_FILENAME_SUFFIX = ".m4s"
)

const (
	TMDB_IMAGE_BASE_URL      = "https://image.tmdb.org/t/p"
	TMDB_ORIGINAL_IMAGE_SIZE = "original"
	TMDB_BACKDROP_SIZE       = "w1280"
	TMDB_POSTER_SIZE         = "w500"
	TMDB_PROFILE_SIZE        = "w185"
	TMDB_LOGO_SIZE           = "w92"
	TMDB_STILL_SIZE          = TMDB_POSTER_SIZE
)

const STATIC_URL_PREFIX = "/api/static/"

const TEMP_FILE_PREFIX = ".tmp-"
