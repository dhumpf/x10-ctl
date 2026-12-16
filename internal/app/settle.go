package app

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

// fileStamp is enough of a FileInfo to tell that a file was rewritten.
type fileStamp struct {
	mod  time.Time
	size int64
}

// stampFile is the zero stamp when the file cannot be read.
func stampFile(path string) fileStamp {
	if path == "" {
		return fileStamp{}
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{mod: fi.ModTime(), size: fi.Size()}
}

// awaitRewrite waits until path no longer matches before, or max passes. It
// replaces a fixed settle delay after a confirmed map edit: the reply says the
// edit happened, this waits only for the robot to write it out. A new stamp
// has to hold for one tick, so a half-written file is not read. A file that
// cannot be read never matches, and the wait is then the full max.
func awaitRewrite(ctx context.Context, path string, before fileStamp, max time.Duration) bool {
	deadline := time.NewTimer(max)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	var seen fileStamp
	for {
		// Changed, and unchanged since the last tick: the write is done.
		if now := stampFile(path); now != (fileStamp{}) && now != before {
			if now == seen {
				return true
			}
			seen = now
		}
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return false
		case <-tick.C:
		}
	}
}

// roomsParamPath is the current map's rooms_param.yaml, or "" with no map.
func roomsParamPath() string {
	meta, err := readMapMeta()
	if err != nil {
		return ""
	}
	return filepath.Join(meta.Dir, "rooms_param.yaml")
}
