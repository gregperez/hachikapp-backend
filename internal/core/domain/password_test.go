package domain_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

type testBlocklist map[string]struct{}

func (b testBlocklist) Blocked(ctx context.Context, password string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_, blocked := b[password]
	return blocked, nil
}

func TestValidatePasswordContext(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		pwd     string
		terms   []string
		wantErr bool
	}{
		{name: "7 runes", pwd: strings.Repeat("a", 7), wantErr: true},
		{name: "8 runes (default minimum)", pwd: strings.Repeat("a", 8)},
		{name: "64 runes", pwd: strings.Repeat("x", 64)},
		{name: "128 runes", pwd: strings.Repeat("z", 128)},
		{name: "129 runes", pwd: strings.Repeat("z", 129), wantErr: true},
		{name: "unicode counted as runes", pwd: strings.Repeat("界", 8)},
		{name: "spaces allowed", pwd: "  a long pass phrase  "},
		{name: "common password", pwd: "correct horse battery staple", wantErr: true},
		{name: "context name", pwd: "safe-ada-lovelace-passphrase", terms: []string{"Ada Lovelace"}, wantErr: true},
		{name: "context email", pwd: "something-wilson-safe", terms: []string{"wilson@example.test"}, wantErr: true},
		{name: "oversized bytes", pwd: strings.Repeat("界", 128) + strings.Repeat("\u0301", 700), wantErr: true},
	}
	blocklist := testBlocklist{"correct horse battery staple": {}}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidatePasswordContext(context.Background(), tc.pwd, blocklist, tc.terms...)
			if tc.wantErr && err == nil {
				t.Fatal("expected error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidatePasswordContextCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := domain.ValidatePasswordContext(ctx, strings.Repeat("a", 8), testBlocklist{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v want context.Canceled", err)
	}
}

func TestValidatePasswordMin(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		pwd     string
		min     int
		terms   []string
		wantErr bool
	}{
		{name: "below a raised minimum", pwd: strings.Repeat("a", 11), min: 12, wantErr: true},
		{name: "at a raised minimum", pwd: strings.Repeat("a", 12), min: 12},
		{name: "runes, not bytes, count", pwd: strings.Repeat("界", 11), min: 12, wantErr: true},
		{name: "at the ceiling", pwd: strings.Repeat("a", 64), min: 64},
		{name: "below the ceiling", pwd: strings.Repeat("a", 63), min: 64, wantErr: true},
		{name: "minimum under the floor is raised to it", pwd: strings.Repeat("a", 7), min: 4, wantErr: true},
		{name: "zero minimum is the floor", pwd: strings.Repeat("a", 7), min: 0, wantErr: true},
		{name: "floor accepted with a low minimum", pwd: strings.Repeat("a", 8), min: 4},
		{name: "maximum stays 128", pwd: strings.Repeat("z", 129), min: 8, wantErr: true},
		{name: "blocklist still applies", pwd: "correct horse battery staple", min: 8, wantErr: true},
		{name: "context terms still apply", pwd: "something-wilson-safe", min: 8, terms: []string{"wilson@example.test"}, wantErr: true},
	}
	blocklist := testBlocklist{"correct horse battery staple": {}}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidatePasswordMin(context.Background(), tc.pwd, tc.min, blocklist, tc.terms...)
			if tc.wantErr && !errors.Is(err, domain.ErrWeakPassword) {
				t.Fatalf("err=%v want ErrWeakPassword", err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
