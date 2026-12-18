package watcher_test

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smartcard-go/piv-lock/internal/watcher"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func waitCount(t *testing.T, c *atomic.Int32, want int32, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if c.Load() == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("lock count = %d, want %d", c.Load(), want)
}

func TestWatcher_ArmRemoveGraceAndLock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var locks atomic.Int32
	events := make(chan watcher.Event, 8)
	w := watcher.New(
		watcher.Config{Grace: 50 * time.Millisecond, Logger: quietLogger()},
		func(_ context.Context, _ string) watcher.ProbeInfo {
			return watcher.ProbeInfo{IsPIV: true, CardUUID: "507773a0-99eb-81d2-f6af-bfc395a05fcf"}
		},
		func(_ context.Context) error {
			locks.Add(1)
			return nil
		},
	)
	go func() { _ = w.Run(ctx, events) }()

	// Insert -> remove -> reinsert before grace expires: must NOT lock.
	events <- watcher.Event{Reader: "Alcor 00", Present: true}
	events <- watcher.Event{Reader: "Alcor 00", Present: false}
	time.Sleep(15 * time.Millisecond)
	events <- watcher.Event{Reader: "Alcor 00", Present: true}
	time.Sleep(80 * time.Millisecond)
	if locks.Load() != 0 {
		t.Fatalf("expected 0 locks after quick reinsert, got %d", locks.Load())
	}

	// Remove and wait past grace: MUST lock once.
	events <- watcher.Event{Reader: "Alcor 00", Present: false}
	waitCount(t, &locks, 1, time.Second)
}

func TestWatcher_IgnoreNonPIVAndWrongUUID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var locks atomic.Int32
	events := make(chan watcher.Event, 8)
	probes := map[string]watcher.ProbeInfo{
		"R-nonpiv": {IsPIV: false},
		"R-wrong":  {IsPIV: true, CardUUID: "11111111-1111-1111-1111-111111111111"},
		"R-good":   {IsPIV: true, CardUUID: "22222222-2222-2222-2222-222222222222"},
	}
	w := watcher.New(
		watcher.Config{
			CardUUID: "22222222-2222-2222-2222-222222222222",
			Grace:    0,
			Logger:   quietLogger(),
		},
		func(_ context.Context, r string) watcher.ProbeInfo { return probes[r] },
		func(_ context.Context) error { locks.Add(1); return nil },
	)
	go func() { _ = w.Run(ctx, events) }()

	events <- watcher.Event{Reader: "R-nonpiv", Present: true}
	events <- watcher.Event{Reader: "R-nonpiv", Present: false}
	events <- watcher.Event{Reader: "R-wrong", Present: true}
	events <- watcher.Event{Reader: "R-wrong", Present: false}
	time.Sleep(30 * time.Millisecond)
	if locks.Load() != 0 {
		t.Fatalf("expected 0 locks for ignored cards, got %d", locks.Load())
	}

	events <- watcher.Event{Reader: "R-good", Present: true}
	events <- watcher.Event{Reader: "R-good", Present: false}
	waitCount(t, &locks, 1, time.Second)
}

func TestWatcher_ReaderPinning(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var locks atomic.Int32
	events := make(chan watcher.Event, 8)
	w := watcher.New(
		watcher.Config{ReaderSelector: "Alcor", Grace: 0, Logger: quietLogger()},
		func(_ context.Context, _ string) watcher.ProbeInfo { return watcher.ProbeInfo{IsPIV: true} },
		func(_ context.Context) error { locks.Add(1); return nil },
	)
	go func() { _ = w.Run(ctx, events) }()

	events <- watcher.Event{Reader: "Other Reader 01", Present: true}
	events <- watcher.Event{Reader: "Other Reader 01", Present: false}
	time.Sleep(30 * time.Millisecond)
	if locks.Load() != 0 {
		t.Fatalf("expected 0 locks for unpinned reader, got %d", locks.Load())
	}

	events <- watcher.Event{Reader: "Alcor Link AK9563 00 00", Present: true}
	events <- watcher.Event{Reader: "Alcor Link AK9563 00 00", Present: false}
	waitCount(t, &locks, 1, time.Second)
}
