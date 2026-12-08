package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"unicode"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/musicbrainz"
)

const (
	defaultAdminName  = "Admin"
	defaultAdminEmail = "admin@sample.com"
)

const (
	defaultAppPort      = 8080
	defaultDBPath       = "db/igloo.db"
	defaultStaticDir    = "static"
	defaultLogsDir      = "logs"
	defaultTranscodeDir = "transcode"
)

type RuntimeConfig struct {
	DBPath                     string
	StaticDir                  string
	LogsDir                    string
	TranscodeDir               string
	Port                       int
	Debug                      bool
	LogToStdout                bool
	SessionCookieSecure        bool
	TrustedProxies             []netip.Prefix
	DefaultAdminName           string
	DefaultAdminEmail          string
	DefaultAdminPassword       string
	TmdbAPIKey                 string
	SpotifyClientID            string
	SpotifyClientSecret        string
	EnableAppleLookups         bool
	EnableMusicBrainz          bool
	MusicBrainzURL             string
	TheAudioDBKey              string
	FanartTVKey                string
	HardwareAccelerationDevice string
	EnableWatcher              bool
	DownloadImages             bool
	MoviesDir                  string
	ShowsDir                   string
	MusicDir                   string
}

const envFile = ".env"

// Read by the settings seed and by the startup check that warns on a mismatch.
const envHardwareAccelerationDevice = "HARDWARE_ACCELERATION_DEVICE"

func LoadRuntimeEnvFile() (bool, error) {
	err := helpers.LoadEnvFile(envFile)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to load %s: %w", envFile, err)
	}
	return true, nil
}

// Both the SPA fallback and the watch-room origin check use this; they must
// normalize identically.
func viteDevServerURL() string {
	return strings.TrimSuffix(strings.TrimSpace(os.Getenv("VITE_DEV_SERVER")), "/")
}

func NewRuntimeConfig() (RuntimeConfig, error) {
	debug := envBool("DEBUG", false)

	port, err := configuredPort()
	if err != nil {
		return RuntimeConfig{}, err
	}

	trustedProxies, err := parseTrustedProxies(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return RuntimeConfig{}, err
	}

	config := RuntimeConfig{
		DBPath:                     envString("DB_PATH", defaultDBPath),
		StaticDir:                  envString("STATIC_DIR", defaultStaticDir),
		LogsDir:                    envString("LOGS_DIR", defaultLogsDir),
		TranscodeDir:               envString("TRANSCODE_DIR", defaultTranscodeDir),
		Port:                       port,
		Debug:                      debug,
		LogToStdout:                envBool("LOG_TO_STDOUT", debug),
		SessionCookieSecure:        envBool("SESSION_COOKIE_SECURE", false),
		TrustedProxies:             trustedProxies,
		DefaultAdminName:           envString("DEFAULT_ADMIN_NAME", defaultAdminName),
		DefaultAdminEmail:          envString("DEFAULT_ADMIN_EMAIL", defaultAdminEmail),
		DefaultAdminPassword:       strings.TrimSpace(os.Getenv("DEFAULT_ADMIN_PASSWORD")),
		TmdbAPIKey:                 strings.TrimSpace(os.Getenv("TMDB_API_KEY")),
		SpotifyClientID:            strings.TrimSpace(os.Getenv("SPOTIFY_CLIENT_ID")),
		SpotifyClientSecret:        strings.TrimSpace(os.Getenv("SPOTIFY_CLIENT_SECRET")),
		EnableAppleLookups:         envBool("ENABLE_APPLE_LOOKUPS", true),
		EnableMusicBrainz:          envBool("ENABLE_MUSICBRAINZ", true),
		MusicBrainzURL:             envString("MUSICBRAINZ_URL", musicbrainz.DefaultURL),
		TheAudioDBKey:              strings.TrimSpace(os.Getenv("THEAUDIODB_API_KEY")),
		FanartTVKey:                strings.TrimSpace(os.Getenv("FANARTTV_API_KEY")),
		HardwareAccelerationDevice: envString(envHardwareAccelerationDevice, helpers.HARDWARE_ACCELERATION_DEVICE_CPU),
		EnableWatcher:              envBool("ENABLE_WATCHER", false),
		DownloadImages:             envBool("DOWNLOAD_IMAGES", false),
		MoviesDir:                  strings.TrimSpace(os.Getenv("MOVIES_DIR")),
		ShowsDir:                   strings.TrimSpace(os.Getenv("SHOWS_DIR")),
		MusicDir:                   strings.TrimSpace(os.Getenv("MUSIC_DIR")),
	}
	return config, nil
}

func configuredPort() (int, error) {
	value := strings.TrimSpace(os.Getenv("PORT"))
	if value == "" {
		return defaultAppPort, nil
	}

	port, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("invalid PORT value %q: %w", value, err)
	}
	if port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid PORT value %q: must be between 1 and 65535", value)
	}
	return port, nil
}

// An IPv4-mapped IPv6 address folds to IPv4, the form the client IP middleware
// compares. A bad entry fails startup.
func parseTrustedProxies(value string) ([]netip.Prefix, error) {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	if len(fields) == 0 {
		return nil, nil
	}

	prefixes := make([]netip.Prefix, 0, len(fields))
	for _, field := range fields {
		if strings.Contains(field, "/") {
			prefix, err := netip.ParsePrefix(field)
			if err != nil {
				return nil, fmt.Errorf("invalid TRUSTED_PROXIES entry %q: %w", field, err)
			}
			addr := prefix.Addr()
			bits := prefix.Bits()
			if addr.Is4In6() {
				if bits < 96 {
					return nil, fmt.Errorf("invalid TRUSTED_PROXIES entry %q: an IPv4-mapped prefix needs at least /96", field)
				}
				addr, bits = addr.Unmap(), bits-96
			}
			prefixes = append(prefixes, netip.PrefixFrom(addr, bits).Masked())
			continue
		}

		addr, err := netip.ParseAddr(field)
		if err != nil {
			return nil, fmt.Errorf("invalid TRUSTED_PROXIES entry %q: %w", field, err)
		}
		if addr.Zone() != "" {
			return nil, fmt.Errorf("invalid TRUSTED_PROXIES entry %q: zoned addresses are not supported", field)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

func envString(name string, fallback string) string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	return value
}

func envBool(name string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}

	parsed, err := strconv.ParseBool(value)
	if err != nil {
		slog.Warn("invalid boolean value for env var, using fallback", "env", name, "value", value, "fallback", fallback)
		return fallback
	}

	return parsed
}
