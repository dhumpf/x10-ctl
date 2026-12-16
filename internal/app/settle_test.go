package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The map-edit reply confirms the edit. The readback only has to wait for the
// robot's write of rooms_param.yaml, so it returns as soon as that lands.
func TestAwaitRewriteReturnsOnWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rooms_param.yaml")
	if err := os.WriteFile(p, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := stampFile(p)
	go func() {
		time.Sleep(60 * time.Millisecond)
		_ = os.WriteFile(p, []byte("a: 12\n"), 0o600)
	}()
	start := time.Now()
	if !awaitRewrite(context.Background(), p, before, 3*time.Second) {
		t.Fatal("rewrite not seen")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v, want well under the 3 s cap", d)
	}
}

func TestAwaitRewriteCapsTheWait(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rooms_param.yaml")
	if err := os.WriteFile(p, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if awaitRewrite(context.Background(), p, stampFile(p), 120*time.Millisecond) {
		t.Fatal("saw a rewrite that never happened")
	}
	if d := time.Since(start); d < 120*time.Millisecond {
		t.Fatalf("returned after %v, before the cap", d)
	}
}

// No map, no path: the wait is the old fixed delay, never shorter.
func TestAwaitRewriteMissingFileWaitsTheCap(t *testing.T) {
	start := time.Now()
	awaitRewrite(context.Background(), "", stampFile(""), 80*time.Millisecond)
	if d := time.Since(start); d < 80*time.Millisecond {
		t.Fatalf("returned after %v", d)
	}
}

func TestAwaitRewriteHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	awaitRewrite(ctx, "", fileStamp{}, 2*time.Second)
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("ignored a cancelled context for %v", d)
	}
}
