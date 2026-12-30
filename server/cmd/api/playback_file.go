package main

import (
	"errors"
	"fmt"
	"os"
	"time"
)

const (
	playbackFileTTL   = 24 * time.Hour
	playbackFileSweep = time.Hour
)

var errPlaybackFileChanged = errors.New("this video's file was changed on the server")

// False once a playback's file is another one than it began with, told by size
// and modification time: a rename or a change of permissions leaves both. Its
// player could mix the two, or go on in other tracks. A client that names no
// playback is not checked.
func (app *Application) playsSameFile(userID int64, media mediaRef, playbackSession string, path string) bool {
	if playbackSession == "" {
		return true
	}
	// A file that cannot be found fails where it is opened, with its own answer.
	stat, err := os.Stat(path)
	if err != nil {
		return true
	}
	key := fmt.Sprintf("%d:%s:%s", userID, media, playbackSession)
	identity := strongFileETag(stat)
	began, known := app.PlaybackFiles.Get(key)
	if known && began != identity {
		return false
	}
	app.PlaybackFiles.SetDefault(key, identity)
	return true
}
