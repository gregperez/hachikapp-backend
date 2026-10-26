package lifecycle

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	initModules "github.com/WilsonSayago/initModules/v2"
)

// VaccineReminderStore is the slice of ports.VaccineReminderPort the dispatcher needs.
type VaccineReminderStore interface {
	FireDue(ctx context.Context, now time.Time, limit int, emailEnabled bool, staleAfter time.Duration) (fired, cancelled int, err error)
}

type VaccineReminderDispatcherConfig struct {
	Interval     time.Duration
	BatchSize    int
	StaleAfter   time.Duration
	EmailEnabled bool
}

// VaccineReminderDispatcher fires due vaccine reminders as owner notifications.
// The first cycle runs in the background goroutine so a failing store never
// blocks startup; a failed cycle is rolled back by the store and retried on
// the next tick.
type VaccineReminderDispatcher struct {
	store  VaccineReminderStore
	cfg    VaccineReminderDispatcherConfig
	logger *slog.Logger
	now    func() time.Time

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func NewVaccineReminderDispatcher(store VaccineReminderStore, cfg VaccineReminderDispatcherConfig, logger *slog.Logger) (*VaccineReminderDispatcher, error) {
	if store == nil {
		return nil, fmt.Errorf("vaccine reminder store is nil")
	}
	if cfg.Interval <= 0 {
		return nil, fmt.Errorf("vaccine reminder interval must be positive")
	}
	if cfg.BatchSize <= 0 {
		return nil, fmt.Errorf("vaccine reminder batch size must be positive")
	}
	if cfg.StaleAfter <= 0 {
		return nil, fmt.Errorf("vaccine reminder stale window must be positive")
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &VaccineReminderDispatcher{store: store, cfg: cfg, logger: logger, now: time.Now}, nil
}

func (d *VaccineReminderDispatcher) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cancel != nil {
		return fmt.Errorf("vaccine reminder dispatcher already started")
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	d.cancel = cancel
	d.done = done
	go d.run(runCtx, done)
	return nil
}

func (d *VaccineReminderDispatcher) Stop(ctx context.Context) error {
	d.mu.Lock()
	cancel := d.cancel
	done := d.done
	d.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		d.clearRun(done)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *VaccineReminderDispatcher) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	d.runCycle(ctx)
	ticker := time.NewTicker(d.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			d.runCycle(ctx)
		}
	}
}

func (d *VaccineReminderDispatcher) runCycle(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	fired, cancelled, err := d.store.FireDue(ctx, d.now().UTC(), d.cfg.BatchSize, d.cfg.EmailEnabled, d.cfg.StaleAfter)
	if err != nil {
		if ctx.Err() == nil {
			d.logger.Error("vaccine reminder cycle failed", "err", err)
		}
		return
	}
	if fired > 0 || cancelled > 0 {
		d.logger.Info("vaccine reminders processed", "fired", fired, "cancelled", cancelled)
	}
}

func (d *VaccineReminderDispatcher) clearRun(done chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.done == done {
		d.cancel = nil
		d.done = nil
	}
}

var _ initModules.Lifecycle = (*VaccineReminderDispatcher)(nil)
