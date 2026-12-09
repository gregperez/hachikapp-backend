package ports

import "context"

// BackgroundJobs runs work after the request has been answered, so the
// answer takes the same time whatever the work is. Run hands job over and
// returns; its error only reports that job could not be handed over (for
// instance during shutdown). job gets a context detached from the request's
// cancellation and bounded by the runner.
type BackgroundJobs interface {
	Run(ctx context.Context, job func(context.Context) error) error
}

// InlineJobs runs each job at once, in the caller (tests, development).
type InlineJobs struct{}

func (InlineJobs) Run(ctx context.Context, job func(context.Context) error) error {
	return job(ctx)
}
