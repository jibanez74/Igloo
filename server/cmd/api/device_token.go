package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

const (
	deviceTokenPrefix   = "igd_"
	maxDeviceNameLength = 100
	// Quick Connect holds these in memory for unauthenticated callers, so they
	// get the name's cap.
	maxDeviceMetadataLength = 100

	deviceLastSeenTTL = 5 * time.Minute

	// Looked up on every request (each HLS segment); revocation evicts, the TTL
	// only bounds deletes that bypass a handler.
	deviceAuthCacheTTL = 30 * time.Second

	deviceInactivityTTL = 90 * 24 * time.Hour

	// SQLite's CURRENT_TIMESTAMP: last_used_at is compared with it as text.
	sqliteTimeLayout = "2006-01-02 15:04:05"
)

// Both sides are zero-padded UTC strings, so string comparison orders chronologically.
func deviceInactivityCutoff(now time.Time) string {
	return now.UTC().Add(-deviceInactivityTTL).Format(sqliteTimeLayout)
}

// crypto/rand.Read never returns an error; it crashes the program instead.
func generateDeviceToken() (string, string) {
	buf := make([]byte, 32)
	rand.Read(buf)

	token := deviceTokenPrefix + base64.RawURLEncoding.EncodeToString(buf)
	return token, hashDeviceToken(token)
}

func hashDeviceToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func validateDeviceInfo(name, platform, appVersion string) error {
	if name == "" || len(name) > maxDeviceNameLength {
		return errors.New("device_name is required and must be at most 100 characters")
	}
	if len(platform) > maxDeviceMetadataLength {
		return fmt.Errorf("platform must be at most %d bytes", maxDeviceMetadataLength)
	}
	if len(appVersion) > maxDeviceMetadataLength {
		return fmt.Errorf("app_version must be at most %d bytes", maxDeviceMetadataLength)
	}
	return nil
}
