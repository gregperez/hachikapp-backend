package controller

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/ratelimit"
)

type stubInvitations struct {
	err      error
	calls    int
	token    string
	password string
}

func (s *stubInvitations) Accept(_ context.Context, token, password string) error {
	s.calls++
	s.token, s.password = token, password
	return s.err
}

func invitationEngine(t *testing.T, uc *stubInvitations, limit int) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	limiter, err := ratelimit.NewMemory(ratelimit.Config{
		Scopes:     map[ports.LoginLimitScope]ratelimit.ScopeConfig{ports.InvitationAcceptLimit: {Limit: limit, Window: time.Hour}},
		MaxEntries: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	NewInvitationController(uc, limiter, nil, []byte("pepper"), engine).RunController()
	return engine
}

func TestInvitationHTTP_AcceptIsPublic(t *testing.T) {
	uc := &stubInvitations{}
	w := doPet(invitationEngine(t, uc, 10), http.MethodPost, "/v1/invitations/accept", `{"token":"tok-1","password":"Paseos-Largos-2026"}`, "application/json")
	if w.Code != http.StatusNoContent {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
	if uc.token != "tok-1" || uc.password != "Paseos-Largos-2026" {
		t.Fatalf("call=%+v", uc)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("headers=%v", w.Header())
	}
}

func TestInvitationHTTP_TokenInPathIsNotARoute(t *testing.T) {
	uc := &stubInvitations{}
	w := doPet(invitationEngine(t, uc, 10), http.MethodPost, "/v1/invitations/tok-1/accept", `{"password":"Paseos-Largos-2026"}`, "application/json")
	if w.Code != http.StatusNotFound || uc.calls != 0 {
		t.Fatalf("code=%d calls=%d", w.Code, uc.calls)
	}
}

func TestInvitationHTTP_InvalidTokenAnswersOneProblem(t *testing.T) {
	// Unknown, expired and used tokens all surface as ErrInvitationInvalid,
	// which is one fixed 404 problem.
	uc := &stubInvitations{err: domain.ErrInvitationInvalid}
	engine := invitationEngine(t, uc, 10)
	var first string
	for i := 0; i < 2; i++ {
		w := doPet(engine, http.MethodPost, "/v1/invitations/accept", `{"token":"tok-x","password":"Paseos-Largos-2026"}`, "application/json")
		p := decodeProblem(t, w)
		if w.Code != http.StatusNotFound || p.Code != httpapi.CodeNotFound {
			t.Fatalf("code=%d problem=%+v", w.Code, p)
		}
		body := strings.Replace(w.Body.String(), p.RequestID, "", 1)
		if first == "" {
			first = body
		} else if body != first {
			t.Fatalf("answers differ: %s vs %s", first, body)
		}
	}
}

func TestInvitationHTTP_ErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		body   string
		status int
		calls  int
	}{
		{"weak password", domain.ErrWeakPassword, `{"token":"t","password":"short"}`, http.StatusUnprocessableEntity, 1},
		{"missing password", nil, `{"token":"t"}`, http.StatusUnprocessableEntity, 0},
		{"missing token", nil, `{"password":"Paseos-Largos-2026"}`, http.StatusUnprocessableEntity, 0},
		{"unknown field", nil, `{"token":"t","password":"x","email":"a@b.c"}`, http.StatusBadRequest, 0},
		{"internal", errors.New("db down"), `{"token":"t","password":"Paseos-Largos-2026"}`, http.StatusInternalServerError, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uc := &stubInvitations{err: tc.err}
			w := doPet(invitationEngine(t, uc, 10), http.MethodPost, "/v1/invitations/accept", tc.body, "application/json")
			if w.Code != tc.status || uc.calls != tc.calls {
				t.Fatalf("code=%d calls=%d body=%s", w.Code, uc.calls, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "db down") {
				t.Fatal("internal error leaked")
			}
		})
	}
}

func TestInvitationHTTP_RateLimitedPerIP(t *testing.T) {
	uc := &stubInvitations{err: domain.ErrInvitationInvalid}
	engine := invitationEngine(t, uc, 3)
	for i := 0; i < 3; i++ {
		if w := doPet(engine, http.MethodPost, "/v1/invitations/accept", `{"token":"t","password":"x"}`, "application/json"); w.Code != http.StatusNotFound {
			t.Fatalf("attempt %d code=%d", i, w.Code)
		}
	}
	w := doPet(engine, http.MethodPost, "/v1/invitations/accept", `{"token":"t","password":"x"}`, "application/json")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("code=%d headers=%v", w.Code, w.Header())
	}
	if uc.calls != 3 {
		t.Fatalf("service reached %d times, want 3", uc.calls)
	}
}
