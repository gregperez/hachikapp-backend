package audit_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	authBaseCore "github.com/WilsonSayago/authBase/v4/core"
	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/audit"
)

type failStore struct{}

func (failStore) Insert(context.Context, domain.AuditEvent) error {
	return errors.New("store down")
}

func (failStore) List(context.Context, domain.AuditListFilter, authBaseDomain.PageRequest) (authBaseDomain.Page[domain.AuditEvent], error) {
	return authBaseDomain.Page[domain.AuditEvent]{}, nil
}

func (failStore) PurgeBefore(context.Context, time.Time) (int64, error) { return 0, nil }

func TestRecorderPersistFailureDoesNotPanicAndLogs(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	rec, err := audit.NewRecorder(slog.New(slog.NewJSONHandler(&buf, nil)), failStore{})
	if err != nil {
		t.Fatal(err)
	}
	rec.Record(context.Background(), authBaseCore.SecurityEvent{
		Type:    authBaseCore.SecurityLoginSuccess,
		ActorID: "user-1",
		Outcome: "success",
	})
	body := buf.String()
	if !strings.Contains(body, "audit persist failed") {
		t.Fatalf("missing failure log: %s", body)
	}
	if strings.Contains(strings.ToLower(body), "password") {
		t.Fatalf("leaked secret: %s", body)
	}
}

type memStore struct {
	failStore
	events []domain.AuditEvent
}

func (m *memStore) Insert(_ context.Context, e domain.AuditEvent) error {
	m.events = append(m.events, e)
	return nil
}

func TestAccessChangePersistsWithAccessSubject(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	store := &memStore{}
	rec, err := audit.NewRecorder(slog.New(slog.NewJSONHandler(&buf, nil)), store)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"access_request", "access_approve", "access_reject", "access_invite", "access_revoke"} {
		rec.AccessChange(context.Background(), action, "actor-1", "access-1")
	}
	rec.AccessChange(context.Background(), "access_unknown", "actor-1", "access-1")
	if len(store.events) != 5 {
		t.Fatalf("events=%d, want 5 (unknown action dropped)", len(store.events))
	}
	e := store.events[0]
	if e.Action != "access_request" || e.Category != domain.AuditCategoryPrivilege || e.ActorID != "actor-1" ||
		e.SubjectType != domain.AuditSubjectAccess || e.SubjectID != "access-1" || e.Outcome != domain.AuditOutcomeSuccess {
		t.Fatalf("event=%+v", e)
	}
}

func TestSetVerificationIsAKnownAction(t *testing.T) {
	t.Parallel()
	store := &memStore{}
	rec, err := audit.NewRecorder(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), store)
	if err != nil {
		t.Fatal(err)
	}
	flag := true
	rec.PrivilegeChange(context.Background(), "set_verification", "admin-1", "vet-1", nil, &flag)
	if len(store.events) != 1 {
		t.Fatalf("set_verification was dropped: %d events", len(store.events))
	}
}

func TestSignupEventsAreSecurityEvents(t *testing.T) {
	t.Parallel()
	store := &memStore{}
	rec, err := audit.NewRecorder(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), store)
	if err != nil {
		t.Fatal(err)
	}
	rec.PrivilegeChange(context.Background(), "signup", "user-1", "user-1", nil, nil)
	rec.PrivilegeChange(context.Background(), "email_verified", "user-1", "user-1", nil, nil)
	rec.PrivilegeChange(context.Background(), "assign_roles", "admin-1", "user-1", []string{"r1"}, nil)
	if len(store.events) != 3 {
		t.Fatalf("events=%d, want 3", len(store.events))
	}
	for i, want := range []string{domain.AuditCategorySecurity, domain.AuditCategorySecurity, domain.AuditCategoryPrivilege} {
		if e := store.events[i]; e.Category != want || e.SubjectType != domain.AuditSubjectUser || e.SubjectID != "user-1" {
			t.Fatalf("event %d=%+v, want category %s", i, e, want)
		}
	}
}
