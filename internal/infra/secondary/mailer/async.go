package mailer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
)

// ErrAsyncClosed is returned by Async.Send after Close.
var ErrAsyncClosed = errors.New("async mailer is closed")

// Async sends email in the background so the caller answers in the same
// time whether or not an email goes out. Send queues the email and returns;
// a fixed pool of workers hands it to the inner mailer with a context
// detached from the request (its values are kept) and bounded by a timeout.
// When the bounded queue is full the email is dropped and logged. Logs never
// carry the recipient, the body or the error text (mail server replies echo
// the recipient), only the error class.
type Async struct {
	inner   ports.Mailer
	logger  *slog.Logger
	timeout time.Duration
	queue   chan asyncJob

	mu       sync.RWMutex
	nworkers int
	started  bool
	closed   bool
	workers  sync.WaitGroup
	done     chan struct{}
}

type asyncJob struct {
	ctx context.Context
	run func(context.Context) error
}

var (
	_ ports.Mailer         = (*Async)(nil)
	_ ports.BackgroundJobs = (*Async)(nil)
)

// ErrAsyncQueueFull is returned by Async.Run when the queue is full (the job
// is dropped and logged).
var ErrAsyncQueueFull = errors.New("async queue is full")

// NewAsync builds the mailer with workers (at least 1) draining a queue of
// size queue (at least 1); the workers run from Start, so building it starts
// no goroutine. Each send to inner is bounded by timeout, which must be
// positive; inner must honour the context it gets (stop when it is done),
// otherwise a stuck send holds its worker past the timeout. A panic in inner
// is recovered and logged (class only) and the worker goes on. A nil logger
// discards. Call Close on shutdown to stop accepting email and drain the
// queue.
func NewAsync(inner ports.Mailer, logger *slog.Logger, queue, workers int, timeout time.Duration) (*Async, error) {
	if isNilMailer(inner) {
		return nil, errors.New("async mailer: inner mailer is required")
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("async mailer: timeout must be positive, got %s", timeout)
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Async{
		inner:    inner,
		logger:   logger,
		timeout:  timeout,
		queue:    make(chan asyncJob, max(queue, 1)),
		nworkers: max(workers, 1),
		done:     make(chan struct{}),
	}, nil
}

// Start runs the workers. Email sent before Start waits in the queue. It is
// idempotent.
func (a *Async) Start() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.startLocked()
}

func (a *Async) startLocked() {
	if a.started {
		return
	}
	a.started = true
	for range a.nworkers {
		a.workers.Add(1)
		go a.work()
	}
	go func() {
		a.workers.Wait()
		close(a.done)
	}()
}

// isNilMailer reports a nil interface or an interface holding a nil pointer.
func isNilMailer(m ports.Mailer) bool {
	if m == nil {
		return true
	}
	v := reflect.ValueOf(m)
	return v.Kind() == reflect.Pointer && v.IsNil()
}

// Send queues email for the inner mailer and returns at once. A full queue
// drops the email (logged) and returns nil; after Close it returns
// ErrAsyncClosed.
func (a *Async) Send(ctx context.Context, email domain.Email) error {
	err := a.Run(ctx, func(ctx context.Context) error { return a.inner.Send(ctx, email) })
	if errors.Is(err, ErrAsyncQueueFull) {
		return nil
	}
	return err
}

// Run queues job (work that ends in sending email, such as issuing a link
// and mailing it) and returns at once; a worker runs it with the same
// detached, time-bounded context and the same logging as Send. A full queue
// drops it (logged) and returns ErrAsyncQueueFull; after Close it returns
// ErrAsyncClosed.
func (a *Async) Run(ctx context.Context, job func(context.Context) error) error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed {
		return ErrAsyncClosed
	}
	select {
	case a.queue <- asyncJob{ctx: context.WithoutCancel(ctx), run: job}:
		return nil
	default:
		a.logger.WarnContext(ctx, "async email dropped: queue full")
		return ErrAsyncQueueFull
	}
}

// Close stops accepting email and waits until the queued emails are sent or
// ctx is done (returning ctx.Err()). It starts the workers if Start was never
// called, so queued email is still sent. It can be called again to keep
// waiting.
func (a *Async) Close(ctx context.Context) error {
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		close(a.queue)
	}
	a.startLocked()
	a.mu.Unlock()
	select {
	case <-a.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *Async) work() {
	defer a.workers.Done()
	for job := range a.queue {
		a.send(job)
	}
}

func (a *Async) send(job asyncJob) {
	ctx, cancel := context.WithTimeout(job.ctx, a.timeout)
	defer cancel()
	defer func() {
		// The panic value may hold the recipient or the body: log only that
		// it happened.
		if recover() != nil {
			a.logger.ErrorContext(ctx, "async email panicked")
		}
	}()
	if err := job.run(ctx); err != nil {
		a.logger.WarnContext(ctx, "async email failed", "error_class", domain.ErrorClass(err))
	}
}
