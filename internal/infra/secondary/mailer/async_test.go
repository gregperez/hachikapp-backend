package mailer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

type ctxKey struct{}

// innerMailer records sends; block holds every send until released.
type innerMailer struct {
	mu      sync.Mutex
	sent    []domain.Email
	ctxErrs []error
	values  []any
	block   chan struct{}
	started chan struct{}
	err     error
	wait    bool // wait for the context deadline
}

func (m *innerMailer) Send(ctx context.Context, e domain.Email) error {
	if m.started != nil {
		m.started <- struct{}{}
	}
	if m.block != nil {
		<-m.block
	}
	if m.wait {
		<-ctx.Done()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, e)
	m.ctxErrs = append(m.ctxErrs, ctx.Err())
	m.values = append(m.values, ctx.Value(ctxKey{}))
	if m.wait {
		return fmt.Errorf("send to <%s>: %w", e.To, ctx.Err())
	}
	return m.err
}

func (m *innerMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

func testEmail(i int) domain.Email {
	return domain.Email{To: fmt.Sprintf("user%d@example.test", i), Subject: "s", Text: "token-secret-" + fmt.Sprint(i)}
}

func checkLogClean(t *testing.T, out string) {
	t.Helper()
	if strings.Contains(out, "@") || strings.Contains(out, "token-secret") || strings.Contains(out, "550") {
		t.Fatalf("log leaks recipient, body or error text: %s", out)
	}
}

func TestAsyncSendsInTheBackgroundWithADetachedContext(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{}
	m := mustAsync(t, inner, slog.New(slog.DiscardHandler), 4, 2, time.Second)
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "req-1"))
	for i := 0; i < 3; i++ {
		if err := m.Send(ctx, testEmail(i)); err != nil {
			t.Fatal(err)
		}
	}
	cancel() // the request ends before the emails go out
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if inner.count() != 3 {
		t.Fatalf("sent=%d, want 3", inner.count())
	}
	for i, err := range inner.ctxErrs {
		if err != nil || inner.values[i] != "req-1" {
			t.Fatalf("send %d: ctx err=%v value=%v, want a live context keeping request values", i, err, inner.values[i])
		}
	}
}

func TestAsyncSendReturnsBeforeTheInnerSend(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{block: make(chan struct{})}
	m := mustAsync(t, inner, slog.New(slog.DiscardHandler), 1, 1, time.Second)
	done := make(chan error, 1)
	go func() { done <- m.Send(context.Background(), testEmail(1)) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Send waited for the inner mailer")
	}
	close(inner.block)
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if inner.count() != 1 {
		t.Fatalf("sent=%d", inner.count())
	}
}

func TestAsyncDropsWhenTheQueueIsFull(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{block: make(chan struct{}), started: make(chan struct{}, 10)}
	var logs bytes.Buffer
	m := mustAsync(t, inner, slog.New(slog.NewTextHandler(&logs, nil)), 1, 1, time.Second)
	ctx := context.Background()
	if err := m.Send(ctx, testEmail(0)); err != nil { // taken by the worker
		t.Fatal(err)
	}
	<-inner.started
	if err := m.Send(ctx, testEmail(1)); err != nil { // queued
		t.Fatal(err)
	}
	if err := m.Send(ctx, testEmail(2)); err != nil { // dropped
		t.Fatalf("drop err=%v, want nil", err)
	}
	close(inner.block)
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if inner.count() != 2 {
		t.Fatalf("sent=%d, want 2 (one dropped)", inner.count())
	}
	out := logs.String()
	if !strings.Contains(out, "queue full") {
		t.Fatalf("no drop log: %s", out)
	}
	checkLogClean(t, out)
}

func TestAsyncLogsFailuresWithoutRecipientOrText(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{err: errors.New("550 mailbox unavailable <user1@example.test>")}
	var logs bytes.Buffer
	m := mustAsync(t, inner, slog.New(slog.NewTextHandler(&logs, nil)), 2, 1, time.Second)
	if err := m.Send(context.Background(), testEmail(1)); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	out := logs.String()
	if !strings.Contains(out, "async email failed") || !strings.Contains(out, "error_class") {
		t.Fatalf("no failure log: %s", out)
	}
	checkLogClean(t, out)
}

func TestAsyncBoundsEachSendWithTheTimeout(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{wait: true}
	var logs bytes.Buffer
	m := mustAsync(t, inner, slog.New(slog.NewTextHandler(&logs, nil)), 1, 1, 20*time.Millisecond)
	if err := m.Send(context.Background(), testEmail(1)); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(inner.ctxErrs) != 1 || !errors.Is(inner.ctxErrs[0], context.DeadlineExceeded) {
		t.Fatalf("ctx errs=%v, want the deadline", inner.ctxErrs)
	}
	out := logs.String()
	if !strings.Contains(out, "error_class=timeout") {
		t.Fatalf("log=%s", out)
	}
	checkLogClean(t, out)
}

func TestAsyncCloseRefusesNewEmailsAndHonoursItsContext(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{block: make(chan struct{}), started: make(chan struct{}, 1)}
	m := mustAsync(t, inner, slog.New(slog.DiscardHandler), 1, 1, time.Second)
	if err := m.Send(context.Background(), testEmail(1)); err != nil {
		t.Fatal(err)
	}
	<-inner.started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := m.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("close err=%v, want the drain deadline", err)
	}
	if err := m.Send(context.Background(), testEmail(2)); !errors.Is(err, ErrAsyncClosed) {
		t.Fatalf("send after close err=%v", err)
	}
	close(inner.block)
	if err := m.Close(context.Background()); err != nil {
		t.Fatalf("second close err=%v", err)
	}
	if inner.count() != 1 {
		t.Fatalf("sent=%d", inner.count())
	}
}

func TestAsyncConcurrentSendAndClose(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{}
	m := mustAsync(t, inner, slog.New(slog.DiscardHandler), 8, 2, time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = m.Send(context.Background(), testEmail(i))
		}()
	}
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

func mustAsync(t *testing.T, inner *innerMailer, logger *slog.Logger, queue, workers int, timeout time.Duration) *Async {
	t.Helper()
	m, err := NewAsync(inner, logger, queue, workers, timeout)
	if err != nil {
		t.Fatal(err)
	}
	m.Start()
	return m
}

func TestAsyncSendsNothingBeforeStartAndCloseDrainsTheQueue(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{}
	m, err := NewAsync(inner, nil, 4, 2, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := m.Send(context.Background(), testEmail(i)); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if n := inner.count(); n != 0 {
		t.Fatalf("sent %d emails before Start", n)
	}
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := inner.count(); n != 2 {
		t.Fatalf("sent %d emails after Close, want the 2 queued", n)
	}
}

func TestAsyncRefusesAMissingInnerMailerOrTimeout(t *testing.T) {
	t.Parallel()
	if _, err := NewAsync(nil, nil, 1, 1, time.Second); err == nil {
		t.Fatal("nil inner mailer accepted")
	}
	var nilInner *innerMailer
	if _, err := NewAsync(nilInner, nil, 1, 1, time.Second); err == nil {
		t.Fatal("typed nil inner mailer accepted")
	}
	for _, timeout := range []time.Duration{0, -time.Second} {
		if _, err := NewAsync(&innerMailer{}, nil, 1, 1, timeout); err == nil {
			t.Fatalf("timeout %v accepted", timeout)
		}
	}
}

// panicMailer panics on its first send and records the later ones.
type panicMailer struct {
	mu    sync.Mutex
	calls int
	sent  []domain.Email
}

func (p *panicMailer) Send(_ context.Context, e domain.Email) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.calls == 1 {
		panic("send to <" + e.To + "> blew up: " + e.Text)
	}
	p.sent = append(p.sent, e)
	return nil
}

func TestAsyncSurvivesAPanickingInnerMailer(t *testing.T) {
	t.Parallel()
	inner := &panicMailer{}
	var logs syncBuffer
	m, err := NewAsync(inner, slog.New(slog.NewTextHandler(&logs, nil)), 4, 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	m.Start()
	for i := 0; i < 3; i++ {
		if err := m.Send(context.Background(), testEmail(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	inner.mu.Lock()
	sent := len(inner.sent)
	inner.mu.Unlock()
	if sent != 2 {
		t.Fatalf("sent %d emails after the panic, want 2 (the worker must keep going)", sent)
	}
	out := logs.String()
	if !strings.Contains(out, "async email panicked") {
		t.Fatalf("panic not logged: %s", out)
	}
	checkLogClean(t, out)
}

// syncBuffer is a bytes.Buffer safe for the worker goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestAsyncRunsJobsInTheBackground(t *testing.T) {
	t.Parallel()
	inner := &innerMailer{}
	var logs syncBuffer
	m := mustAsync(t, inner, slog.New(slog.NewTextHandler(&logs, nil)), 4, 1, time.Second)
	ran := make(chan any, 2)
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "req-9"))
	if err := m.Run(ctx, func(ctx context.Context) error {
		ran <- ctx.Value(ctxKey{})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Run(ctx, func(context.Context) error { return errors.New("failed for user0@example.test") }); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := <-ran; v != "req-9" {
		t.Fatalf("job context value=%v", v)
	}
	out := logs.String()
	if !strings.Contains(out, "async email failed") {
		t.Fatalf("job failure not logged: %s", out)
	}
	checkLogClean(t, out)
	if err := m.Run(context.Background(), func(context.Context) error { return nil }); !errors.Is(err, ErrAsyncClosed) {
		t.Fatalf("run after close err=%v", err)
	}
}

func TestAsyncRunReportsAFullQueue(t *testing.T) {
	t.Parallel()
	m, err := NewAsync(&innerMailer{}, nil, 1, 1, time.Second) // not started: nothing drains
	if err != nil {
		t.Fatal(err)
	}
	noop := func(context.Context) error { return nil }
	if err := m.Run(context.Background(), noop); err != nil {
		t.Fatal(err)
	}
	if err := m.Run(context.Background(), noop); !errors.Is(err, ErrAsyncQueueFull) {
		t.Fatalf("err=%v, want ErrAsyncQueueFull", err)
	}
	if err := m.Send(context.Background(), testEmail(1)); err != nil {
		t.Fatalf("Send on a full queue err=%v, want nil (dropped and logged)", err)
	}
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
