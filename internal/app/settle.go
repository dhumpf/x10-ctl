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

// settleView waits for the rewrite, then reads the rooms back until applied
// accepts them or max runs out. Another writer's rewrite can end awaitRewrite
// early, so the values are checked, not the stamp. verified is false when the
// readback never showed them.
func settleView(ctx context.Context, path string, before fileStamp, max time.Duration,
	read func() (*RoomsView, error), applied func(*RoomsView) bool) (view *RoomsView, verified bool) {
	deadline := time.Now().Add(max)
	awaitRewrite(ctx, path, before, max)
	for {
		view, _ = read()
		if view != nil && applied(view) {
			return view, true
		}
		if time.Now().After(deadline) {
			return view, false
		}
		select {
		case <-ctx.Done():
			return view, false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// editSettle caps the readback after a map edit. A verified edit returns as
// soon as the values show. The lock is held throughout, so a room clean does
// not read the file before a slow rewrite lands.
const editSettle = 3 * time.Second

// unverifiedWarning goes in an edit reply the readback did not confirm.
const unverifiedWarning = "the robot acknowledged the edit, but the readback does not show it yet"

// editReply is the reply to an acknowledged map edit.
func editReply(view *RoomsView, verified bool) map[string]any {
	out := map[string]any{"ok": true, "bus": "local", "view": view}
	if !verified {
		out["warning"] = unverifiedWarning
	}
	return out
}

// paramsApplied reports whether view shows the requested per-room values and
// switches. Only the range-checked fields are compared.
func paramsApplied(want []RoomDetail, enable, smart *bool) func(*RoomsView) bool {
	return func(v *RoomsView) bool {
		if enable != nil && v.CustomEnable != *enable {
			return false
		}
		if smart != nil && v.SmartMode != *smart {
			return false
		}
		got := map[int]*RoomParams{}
		order := map[int]int{}
		for _, r := range v.Rooms {
			got[r.ID] = r.Params
			order[r.ID] = r.Order
		}
		for _, w := range want {
			// Order is sent whenever it is positive, with or without params, so
			// verify it on its own rather than only inside the params branch.
			if w.Order > 0 && order[w.ID] != w.Order {
				return false
			}
			if w.Params == nil {
				continue
			}
			g := got[w.ID]
			if g == nil || g.CleanType != w.Params.CleanType || g.Fan != w.Params.Fan ||
				g.MopWater != w.Params.MopWater || g.CleanExtent != w.Params.CleanExtent {
				return false
			}
			// CornerClean and CleanTimes are transmitted only when set, so
			// verify each only when it was sent.
			if w.Params.CornerClean != 0 && g.CornerClean != w.Params.CornerClean {
				return false
			}
			if w.Params.CleanTimes > 0 && g.CleanTimes != w.Params.CleanTimes {
				return false
			}
		}
		return true
	}
}

// namesApplied reports whether view shows every requested room name.
func namesApplied(want []RoomDetail) func(*RoomsView) bool {
	return func(v *RoomsView) bool {
		got := map[int]string{}
		for _, r := range v.Rooms {
			got[r.ID] = r.Name
		}
		for _, w := range want {
			if w.ID > 0 && w.Name != "" && got[w.ID] != w.Name {
				return false
			}
		}
		return true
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
