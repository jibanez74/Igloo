package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

type remuxSafetyVerdict struct {
	Safe   bool
	Reason string
}

func sourceStreamFingerprintBase(source playbackSource, streamIndex int64) string {
	return fmt.Sprintf("%d:%d:%d:%s", source.FileID, streamIndex, source.Size, source.UpdatedAt)
}

// Bump whenever the remux FFmpeg arguments or ValidateRemuxSafety change, so
// older verdicts are discarded.
const remuxVerdictProducerRevision = 2

// Includes the stream properties the safety decision reads, so a rescan that
// changes stream rows without touching the file invalidates the verdict. The
// producer is keyed too (ffmpegVersion, remuxVerdictProducerRevision); a
// mismatch fails open into one fresh preflight.
func remuxSafetyFingerprint(
	source playbackSource,
	video *database.VideoStream,
	ffmpegVersion string,
) string {
	dolbyVision := "none"
	if video.DvBlSignalCompatibilityID.Valid {
		dolbyVision = fmt.Sprintf("%d.%d", video.DvProfile.Int64, video.DvBlSignalCompatibilityID.Int64)
	}
	return fmt.Sprintf(
		"%s:%s:%s:%d:%s:%s:dv%s:p%d:%s",
		sourceStreamFingerprintBase(source, video.StreamIndex),
		video.Codec,
		video.CodecProfile.String,
		video.BitDepth.Int64,
		video.PixelFormat.String,
		video.FieldOrder.String,
		dolbyVision,
		remuxVerdictProducerRevision,
		ffmpegVersion,
	)
}

type persistedRemuxVerdict struct {
	Fingerprint string
	Safe        bool
	Reason      string
}

func (app *Application) readRemuxVerdictRow(ctx context.Context, source playbackSource, streamIndex int64) (persistedRemuxVerdict, error) {
	if source.Ref.Kind == mediaKindEpisode {
		row, err := app.Queries.GetShowRemuxSafetyVerdict(ctx, database.GetShowRemuxSafetyVerdictParams{
			FileID:      source.FileID,
			StreamIndex: streamIndex,
		})
		if err != nil {
			return persistedRemuxVerdict{}, err
		}
		return persistedRemuxVerdict{Fingerprint: row.Fingerprint, Safe: row.Safe, Reason: row.Reason}, nil
	}

	row, err := app.Queries.GetRemuxSafetyVerdict(ctx, database.GetRemuxSafetyVerdictParams{
		MovieID:     source.FileID,
		StreamIndex: streamIndex,
	})
	if err != nil {
		return persistedRemuxVerdict{}, err
	}
	return persistedRemuxVerdict{Fingerprint: row.Fingerprint, Safe: row.Safe, Reason: row.Reason}, nil
}

func (app *Application) writeRemuxVerdictRow(ctx context.Context, source playbackSource, streamIndex int64, row persistedRemuxVerdict) error {
	if source.Ref.Kind == mediaKindEpisode {
		return app.Queries.UpsertShowRemuxSafetyVerdict(ctx, database.UpsertShowRemuxSafetyVerdictParams{
			FileID:      source.FileID,
			StreamIndex: streamIndex,
			Fingerprint: row.Fingerprint,
			Safe:        row.Safe,
			Reason:      row.Reason,
		})
	}

	return app.Queries.UpsertRemuxSafetyVerdict(ctx, database.UpsertRemuxSafetyVerdictParams{
		MovieID:     source.FileID,
		StreamIndex: streamIndex,
		Fingerprint: row.Fingerprint,
		Safe:        row.Safe,
		Reason:      row.Reason,
	})
}

func (app *Application) getRemuxSafetyVerdict(
	ctx context.Context,
	source playbackSource,
	streamIndex int64,
	fingerprint string,
) (remuxSafetyVerdict, bool) {
	row, err := app.readRemuxVerdictRow(ctx, source, streamIndex)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			app.Logger.Warn("failed to read remux safety verdict",
				"media", source.Ref.String(),
				"stream_index", streamIndex,
				"error", err,
			)
		}
		return remuxSafetyVerdict{}, false
	}

	if row.Fingerprint != fingerprint {
		return remuxSafetyVerdict{}, false
	}

	return remuxSafetyVerdict{
		Safe:   row.Safe,
		Reason: row.Reason,
	}, true
}

// Uses context.Background(): the verdict cost a multi-second preflight and must
// not be lost to a client disconnect.
func (app *Application) setRemuxSafetyVerdict(
	source playbackSource,
	streamIndex int64,
	fingerprint string,
	safe bool,
	reason string,
) {
	err := app.writeRemuxVerdictRow(context.Background(), source, streamIndex, persistedRemuxVerdict{
		Fingerprint: fingerprint,
		Safe:        safe,
		Reason:      reason,
	})
	if err != nil {
		app.Logger.Warn("failed to persist remux safety verdict",
			"media", source.Ref.String(),
			"stream_index", streamIndex,
			"error", err,
		)
	}
}

// Returns how many leading segments may be validated: fewer than segmentCount
// when FFmpeg exited cleanly with at least one. An error exit, a clean exit
// with nothing complete, or ctx ending is a failure.
func waitForRemuxPreflight(ctx context.Context, session *HLSSession, segmentCount int, timeout time.Duration) (int, error) {
	initPath := filepath.Join(session.TempDir, helpers.HLS_INIT_FILENAME)
	deadline := time.Now().Add(timeout)
	poll := time.NewTicker(hlsRemuxPreflightPoll)
	defer poll.Stop()

	for time.Now().Before(deadline) {
		if fileReady(initPath) {
			completed := completedLeadingHLSSegments(session, segmentCount)
			if completed == segmentCount {
				return segmentCount, nil
			}
		}

		exited, exitErr := session.exitStatus()

		if exited {
			if !fileReady(initPath) {
				if exitErr != nil {
					return 0, fmt.Errorf("init segment was not generated before ffmpeg exit: %w", exitErr)
				}
				return 0, fmt.Errorf("init segment was not generated before ffmpeg exit")
			}

			completed := completedLeadingHLSSegments(session, segmentCount)
			if completed == segmentCount {
				return segmentCount, nil
			}
			cleanExit := exitErr == nil
			if cleanExit && completed > 0 {
				return completed, nil
			}

			name := hlsSegmentFilename(completed)
			if exitErr != nil {
				return 0, fmt.Errorf("segment %q was not completed before ffmpeg exit: %w", name, exitErr)
			}
			return 0, fmt.Errorf("segment %q was not completed before ffmpeg exit", name)
		}

		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("remux preflight stopped: %w", context.Cause(ctx))
		case <-poll.C:
		}
	}

	return 0, fmt.Errorf(
		"timed out waiting for %d complete remux segments after %s",
		segmentCount,
		timeout,
	)
}

func completedLeadingHLSSegments(session *HLSSession, limit int) int {
	for i := 0; i < limit; i++ {
		if !segmentReady(session, hlsSegmentFilename(i)) {
			return i
		}
	}
	return limit
}

func hlsSegmentFilename(index int) string {
	return fmt.Sprintf("%s%d%s", helpers.HLS_SEGMENT_FILENAME_PREFIX, index, helpers.HLS_SEGMENT_FILENAME_SUFFIX)
}
