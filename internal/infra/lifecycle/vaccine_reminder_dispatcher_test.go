package lifecycle

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeReminderStore struct {
	mu    sync.Mutex
	calls []fireCall
	err   error
	ch    chan struct{}
}

type fireCall struct {
	now   time.Time
	limit int
	email bool
	stale time.Duration
}

func (f *fakeReminderStore) FireDue(_ context.Context, now time.Time, limit int, email bool, stale time.Duration) (int, int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fireCall{now, limit, email, stale})
	err := f.err
	f.mu.Unlock()
	select {
	case f.ch <- struct{}{}:
	default:
	}
	return 1, 2, err
}

func reminderCfg() VaccineReminderDispatcherConfig {
	return VaccineReminderDispatcherConfig{Interval: time.Hour, BatchSize: 50, StaleAfter: 72 * time.Hour, EmailEnabled: true}
}

func TestNewVaccineReminderDispatcherValidates(t *testing.T) {
	if _, err := NewVaccineReminderDispatcher(nil, reminderCfg(), nil); err == nil {
		t.Fatal("nil store must fail")
	}
	for _, mutate := range []func(*VaccineReminderDispatcherConfig){
		func(c *VaccineReminderDispatcherConfig) { c.Interval = 0 },
		func(c *VaccineReminderDispatcherConfig) { c.BatchSize = 0 },
		func(c *VaccineReminderDispatcherConfig) { c.StaleAfter = 0 },
	} {
		cfg := reminderCfg()
		mutate(&cfg)
		if _, err := NewVaccineReminderDispatcher(&fakeReminderStore{}, cfg, nil); err == nil {
			t.Fatalf("config %+v must fail", cfg)
		}
	}
}

func TestVaccineReminderCycleUsesClockAndConfig(t *testing.T) {
	store := &fakeReminderStore{}
	d, err := NewVaccineReminderDispatcher(store, reminderCfg(), nil)
	if err != nil {
		t.Fatal(err)
	}
	fixed := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return fixed }
	d.runCycle(context.Background())
	want := fireCall{fixed, 50, true, 72 * time.Hour}
	if len(store.calls) != 1 || store.calls[0] != want {
		t.Fatalf("calls=%v", store.calls)
	}
	store.err = errors.New("boom")
	d.runCycle(context.Background()) // must log, not panic
	if len(store.calls) != 2 {
		t.Fatalf("calls=%v", store.calls)
	}
}

func TestVaccineReminderStartRunsInBackgroundAndStops(t *testing.T) {
	store := &fakeReminderStore{ch: make(chan struct{}, 4), err: errors.New("down")}
	cfg := reminderCfg()
	cfg.Interval = 10 * time.Millisecond
	d, err := NewVaccineReminderDispatcher(store, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(context.Background()); err != nil {
		t.Fatalf("start must not fail on a failing store: %v", err)
	}
	if err := d.Start(context.Background()); err == nil {
		t.Fatal("second start must fail")
	}
	for i := 0; i < 2; i++ {
		select {
		case <-store.ch:
		case <-time.After(2 * time.Second):
			t.Fatal("dispatcher did not run")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := d.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}
