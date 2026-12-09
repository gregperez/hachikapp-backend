package services_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

// recordingClearer records ClearPendingSignup calls and fails with err.
type recordingClearer struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (c *recordingClearer) ClearPendingSignup(_ context.Context, userID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, userID)
	return c.err
}

func TestSetActiveFalseAlwaysClearsThePendingSignup(t *testing.T) {
	t.Parallel()
	for _, active := range []bool{true, false} {
		repo := newMemUsers()
		repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("u1", "Ada", "ada@example.test", nil, false, active)})
		clearer := &recordingClearer{}
		svc := services.NewUserService(repo, nil, nil).WithPendingSignups(clearer)
		// A pending self-registered account is already inactive: deactivating
		// it must still clear its signup state so its verify link stops working.
		if err := svc.SetActive(context.Background(), "admin", "u1", false); err != nil {
			t.Fatalf("active=%v: %v", active, err)
		}
		if len(clearer.calls) != 1 || clearer.calls[0] != "u1" {
			t.Fatalf("active=%v: clear calls=%v, want [u1]", active, clearer.calls)
		}
		if got, _ := repo.FindById(context.Background(), "u1"); got.GetActive() {
			t.Fatalf("active=%v: account still active", active)
		}
	}
}

func TestSetActiveTrueDoesNotClearThePendingSignup(t *testing.T) {
	t.Parallel()
	repo := newMemUsers()
	repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("u1", "Ada", "ada@example.test", nil, false, false)})
	clearer := &recordingClearer{}
	svc := services.NewUserService(repo, nil, nil).WithPendingSignups(clearer)
	if err := svc.SetActive(context.Background(), "admin", "u1", true); err != nil {
		t.Fatal(err)
	}
	if len(clearer.calls) != 0 {
		t.Fatalf("activation cleared the signup: %v", clearer.calls)
	}
}

func TestSetActiveFalseKeepsTheAccountWhenClearingFails(t *testing.T) {
	t.Parallel()
	repo := newMemUsers()
	repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("u1", "Ada", "ada@example.test", nil, false, true)})
	clearErr := errors.New("db down")
	svc := services.NewUserService(repo, nil, nil).WithPendingSignups(&recordingClearer{err: clearErr})
	if err := svc.SetActive(context.Background(), "admin", "u1", false); !errors.Is(err, clearErr) {
		t.Fatalf("err=%v, want the clear failure", err)
	}
	if got, _ := repo.FindById(context.Background(), "u1"); !got.GetActive() || len(repo.revoked) != 0 {
		t.Fatal("account deactivated although clearing its signup failed")
	}
}
