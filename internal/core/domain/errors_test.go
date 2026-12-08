package domain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type smtpReply struct{ text string }

func (e *smtpReply) Error() string { return e.text }

func TestErrorClassHidesTheErrorText(t *testing.T) {
	t.Parallel()
	reply := &smtpReply{"550 unknown <ana@example.test>"}
	cases := map[string]struct {
		err  error
		want string
	}{
		"nil":      {nil, ""},
		"timeout":  {fmt.Errorf("send: %w", context.DeadlineExceeded), "timeout"},
		"canceled": {fmt.Errorf("send: %w", context.Canceled), "canceled"},
		"wrapped":  {fmt.Errorf("send <ana@example.test>: %w", reply), "*domain.smtpReply"},
		"plain":    {errors.New("rcpt ana@example.test"), "*errors.errorString"},
	}
	for name, tc := range cases {
		got := ErrorClass(tc.err)
		if got != tc.want || strings.Contains(got, "@") {
			t.Fatalf("%s: class=%q, want %q", name, got, tc.want)
		}
	}
}
