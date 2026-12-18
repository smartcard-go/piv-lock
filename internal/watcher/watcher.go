// Package watcher implements the PIV card presence state machine:
// wait -> arm (when matching PIV card is present) -> grace timer on removal -> lock.
package watcher

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"uuid"

	"github.com/smartcard-go/clikit/cobrax"
	"github.com/smartcard-go/pcsc"
	"github.com/smartcard-go/piv"
)

// Event represents a smartcard arrival or departure.
type Event struct {
	Reader  string
	Present bool
}

// ProbeInfo is the unauthenticated metadata returned for an inserted card.
type ProbeInfo struct {
	IsPIV    bool
	CardUUID string // canonical UUID string, or "" if absent
}

// ProbeFunc inspects reader when a card is inserted.
type ProbeFunc func(ctx context.Context, reader string) ProbeInfo

// LockFunc locks the user's session.
type LockFunc func(ctx context.Context) error

// NotifyFunc sends an optional user notification.
type NotifyFunc func(ctx context.Context, title, body string)

// Config configures Watcher behavior.
type Config struct {
	// ReaderSelector pins watching to one reader (exact name, index, or substring).
	ReaderSelector string
	// CardUUID pins arming to a specific CHUID CardUUID (case-insensitive).
	CardUUID string
	// AnyCard arms on any smartcard, not just PIV cards.
	AnyCard bool
	// Grace is how long to wait after card removal before locking.
	Grace time.Duration
	// Notify sends desktop notifications on card removal / lock.
	Notify NotifyFunc
	Logger *slog.Logger
}

// Watcher monitors card events and locks on removal of the armed card.
type Watcher struct {
	cfg   Config
	probe ProbeFunc
	lock  LockFunc
}

// New constructs a Watcher.
func New(cfg Config, probe ProbeFunc, lock LockFunc) *Watcher {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Watcher{cfg: cfg, probe: probe, lock: lock}
}

// Run consumes events until ctx is canceled or events closes.
func (w *Watcher) Run(ctx context.Context, events <-chan Event) error {
	var (
		armedReader string
		armedUUID   string
		timer       *time.Timer
		timerCh     <-chan time.Time
	)
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}
	defer stopTimer()

	wantUUID := strings.ToLower(strings.TrimSpace(w.cfg.CardUUID))
	log := w.cfg.Logger

	for {
		select {
		case <-ctx.Done():
			return nil

		case <-timerCh:
			timer = nil
			timerCh = nil
			log.InfoContext(ctx, "grace period elapsed; locking session", "reader", armedReader)
			armedReader = ""
			armedUUID = ""
			if err := w.lock(ctx); err != nil {
				log.ErrorContext(ctx, "failed to lock session", "err", err)
			}

		case ev, ok := <-events:
			if !ok {
				return nil
			}
			if sel := strings.TrimSpace(w.cfg.ReaderSelector); sel != "" {
				if !cobrax.MatchReader(ev.Reader, sel, -1) {
					log.DebugContext(ctx, "ignoring event from non-matching reader", "reader", ev.Reader)
					continue
				}
			}

			if ev.Present {
				info := w.probe(ctx, ev.Reader)
				if !w.cfg.AnyCard && !info.IsPIV {
					log.DebugContext(ctx, "ignoring non-PIV card", "reader", ev.Reader)
					continue
				}
				gotUUID := strings.ToLower(strings.TrimSpace(info.CardUUID))
				if wantUUID != "" && gotUUID != wantUUID {
					log.DebugContext(ctx, "ignoring PIV card with non-matching UUID", "reader", ev.Reader, "uuid", info.CardUUID)
					continue
				}
				if timer != nil && (ev.Reader == armedReader || (armedUUID != "" && gotUUID == armedUUID)) {
					stopTimer()
					log.InfoContext(ctx, "card reinserted within grace period; lock canceled", "reader", ev.Reader)
					armedReader = ev.Reader
					armedUUID = gotUUID
					continue
				}
				if armedReader == "" {
					armedReader = ev.Reader
					armedUUID = gotUUID
					log.InfoContext(ctx, "armed on card", "reader", ev.Reader, "uuid", info.CardUUID, "piv", info.IsPIV)
				}
				continue
			}

			// Card removed.
			if armedReader == "" || ev.Reader != armedReader {
				continue
			}
			if w.cfg.Grace <= 0 {
				log.InfoContext(ctx, "armed card removed; locking immediately", "reader", ev.Reader)
				armedReader = ""
				armedUUID = ""
				if err := w.lock(ctx); err != nil {
					log.ErrorContext(ctx, "failed to lock session", "err", err)
				}
				continue
			}
			log.InfoContext(ctx, "armed card removed; starting grace timer", "reader", ev.Reader, "grace", w.cfg.Grace)
			if w.cfg.Notify != nil {
				go w.cfg.Notify(ctx, "PIV card removed", fmt.Sprintf("Locking screen in %s…", w.cfg.Grace))
			}
			stopTimer()
			timer = time.NewTimer(w.cfg.Grace)
			timerCh = timer.C
		}
	}
}

// ProbePCSC checks whether reader holds a PIV application (without PIN) and
// reads its CHUID CardUUID if present.
func ProbePCSC(ctx context.Context, reader string) ProbeInfo {
	conn, err := pcsc.Reader(reader).Connect(ctx)
	if err != nil {
		return ProbeInfo{}
	}
	defer func() { _ = conn.Close() }()
	info, err := piv.Do(ctx, conn, func(c *piv.Card) (ProbeInfo, error) {
		p := ProbeInfo{IsPIV: true}
		if ch, err := c.CHUID(ctx); err == nil && ch.CardUUID != (uuid.UUID{}) {
			p.CardUUID = ch.CardUUID.String()
		}
		return p, nil
	})
	if err != nil {
		return ProbeInfo{}
	}
	return info
}
