package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// stubUnverified answers EmailNotVerified for one email and password.
type stubUnverified struct {
	email, password string
	err             error
	calls           int
}

func (s *stubUnverified) EmailNotVerified(_ context.Context, email, password string) (bool, error) {
	s.calls++
	return email == s.email && password == s.password, s.err
}

func TestLogin_PendingEmailAccountAnswersEmailNotVerified(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctrl := rateLimitController(t, nil, 3, 100, 3)
	checker := &stubUnverified{email: "pending@example.test", password: "right-password"}
	ctrl.WithUnverifiedLogin(checker)
	engine := gin.New()
	engine.POST("/v1/auth/login", ctrl.Login())
	request := func(email, password string) (*httptest.ResponseRecorder, httpapi.Problem) {
		body := `{"email":"` + email + `","password":"` + password + `"}`
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "192.0.2.1:1000"
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		var p httpapi.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		return rec, p
	}

	rec, p := request("pending@example.test", "right-password")
	if rec.Code != http.StatusUnauthorized || p.Code != httpapi.CodeEmailNotVerified {
		t.Fatalf("pending + right password: status=%d code=%q", rec.Code, p.Code)
	}
	rec, p = request("pending@example.test", "wrong-password")
	if rec.Code != http.StatusUnauthorized || p.Code != httpapi.CodeUnauthorized || p.Detail != "Invalid credentials" {
		t.Fatalf("pending + wrong password: status=%d problem=%+v", rec.Code, p)
	}
	// Both failures counted against the account quota (3): the next one is
	// still answered, the one after is limited.
	if rec, _ = request("pending@example.test", "right-password"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("third attempt status=%d", rec.Code)
	}
	if rec, _ = request("pending@example.test", "right-password"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("an unverified login reset the quota: status=%d", rec.Code)
	}
	// A successful login never asks.
	calls := checker.calls
	if rec, _ = request("other@example.test", "accepted"); rec.Code != http.StatusOK || checker.calls != calls {
		t.Fatalf("successful login status=%d checker calls=%d", rec.Code, checker.calls-calls)
	}
}

func TestLogin_UnverifiedCheckFailureIsAServerError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctrl := rateLimitController(t, nil, 3, 100, 3)
	ctrl.WithUnverifiedLogin(&stubUnverified{err: errors.New("db down")})
	engine := gin.New()
	engine.POST("/v1/auth/login", ctrl.Login())
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(`{"email":"a@example.test","password":"bad"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "192.0.2.1:1000"
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "db down") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
