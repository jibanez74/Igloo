package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

var errQuickConnectCapacityReached = errors.New("quick connect pending-code capacity reached")

const (
	quickConnectCodeTTL    = 5 * time.Minute
	quickConnectCodeLength = 6

	// Ceiling so the public initiate endpoint cannot grow the map unbounded
	// from many source IPs; the per-IP limiter caps one IP at ~50 live entries.
	quickConnectMaxPendingCodes = 1000

	// No I, L, O, 0 or 1, so codes read unambiguously on a TV screen.
	quickConnectCodeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
)

type quickConnectDeviceInfo struct {
	deviceName string
	platform   string
	appVersion string
}

type quickConnectEntry struct {
	quickConnectDeviceInfo
	secretHash     [32]byte
	approvedUserID int64
	// The approving session's: a password change since ends the approval.
	approvedSessionVersion int64
	expiresAt              time.Time
	// Set while a redeem is issuing the device token, so a second request for
	// the code cannot issue another.
	issuing bool
}

// Codes are short-lived and not persisted: a restart just forces a new code.
// Expired entries are purged lazily on every operation.
type QuickConnectBroker struct {
	mu      sync.Mutex
	entries map[string]*quickConnectEntry
	now     func() time.Time
}

func NewQuickConnectBroker() *QuickConnectBroker {
	return &QuickConnectBroker{entries: make(map[string]*quickConnectEntry), now: time.Now}
}

func (b *QuickConnectBroker) Initiate(deviceName, platform, appVersion string) (string, string, error) {
	secretBytes := make([]byte, 32)
	rand.Read(secretBytes)
	secret := base64.RawURLEncoding.EncodeToString(secretBytes)

	b.mu.Lock()
	defer b.mu.Unlock()
	b.purgeExpiredLocked()

	if len(b.entries) >= quickConnectMaxPendingCodes {
		return "", "", errQuickConnectCapacityReached
	}

	var code string
	for {
		code = generateQuickConnectCode()
		_, exists := b.entries[code]
		if !exists {
			break
		}
	}

	b.entries[code] = &quickConnectEntry{
		quickConnectDeviceInfo: quickConnectDeviceInfo{deviceName: deviceName, platform: platform, appVersion: appVersion},
		secretHash:             sha256.Sum256([]byte(secret)),
		expiresAt:              b.now().Add(quickConnectCodeTTL),
	}
	return code, secret, nil
}

func (b *QuickConnectBroker) Approve(code string, userID, sessionVersion int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.purgeExpiredLocked()

	entry, ok := b.entries[code]
	if !ok {
		return false
	}
	if entry.approvedUserID != 0 {
		return false
	}

	entry.approvedUserID = userID
	entry.approvedSessionVersion = sessionVersion
	return true
}

// ok is false exactly when Approve would fail, so lookup leaks nothing extra.
func (b *QuickConnectBroker) Lookup(code string) (quickConnectDeviceInfo, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.purgeExpiredLocked()

	entry, ok := b.entries[code]
	if !ok {
		return quickConnectDeviceInfo{}, false
	}
	if entry.approvedUserID != 0 {
		return quickConnectDeviceInfo{}, false
	}
	return entry.quickConnectDeviceInfo, true
}

type redeemStatus int

const (
	redeemNotFound redeemStatus = iota
	redeemPending
	redeemApproved
)

type redeemResult struct {
	quickConnectDeviceInfo
	status         redeemStatus
	userID         int64
	sessionVersion int64
}

// An approved entry is claimed, not consumed: the caller issues the device
// token, then calls Consume on success or Release on failure, so a failed
// issuance stays redeemable on the next poll. While claimed, another redeem
// reports pending.
func (b *QuickConnectBroker) Redeem(code, secret string) redeemResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.purgeExpiredLocked()

	entry, ok := b.entries[code]
	if !ok {
		return redeemResult{status: redeemNotFound}
	}

	secretHash := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(secretHash[:], entry.secretHash[:]) != 1 {
		return redeemResult{status: redeemNotFound}
	}

	if entry.approvedUserID == 0 || entry.issuing {
		return redeemResult{status: redeemPending}
	}

	entry.issuing = true
	return redeemResult{
		quickConnectDeviceInfo: entry.quickConnectDeviceInfo,
		status:                 redeemApproved,
		userID:                 entry.approvedUserID,
		sessionVersion:         entry.approvedSessionVersion,
	}
}

func (b *QuickConnectBroker) Consume(code string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.entries, code)
}

// The entry may already have expired and been purged; the TTL bounds a claim
// nobody releases.
func (b *QuickConnectBroker) Release(code string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	entry, ok := b.entries[code]
	if ok {
		entry.issuing = false
	}
}

func (b *QuickConnectBroker) purgeExpiredLocked() {
	now := b.now()
	for code, entry := range b.entries {
		if now.After(entry.expiresAt) {
			delete(b.entries, code)
		}
	}
}

func generateQuickConnectCode() string {
	// 256 is not a multiple of the alphabet length, so plain modulo would favor
	// the first 256%len symbols. Bytes at or above the largest whole multiple
	// are redrawn (~3% of the time).
	unbiasedLimit := 256 - (256 % len(quickConnectCodeAlphabet))

	code := make([]byte, 0, quickConnectCodeLength)
	buf := make([]byte, quickConnectCodeLength)

	for len(code) < quickConnectCodeLength {
		rand.Read(buf)
		for _, v := range buf {
			if int(v) >= unbiasedLimit {
				continue
			}

			code = append(code, quickConnectCodeAlphabet[int(v)%len(quickConnectCodeAlphabet)])
			if len(code) == quickConnectCodeLength {
				break
			}
		}
	}
	return string(code)
}
