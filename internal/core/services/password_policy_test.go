package services_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/WilsonSayago/authBase/v4/infra/secundary"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/core/services"
)

// policyPassword returns a password of n runes that holds none of the names
// or email parts the fixtures below use.
func policyPassword(n int) string {
	const pool = "Kq7#mZp2xY9!wLr4Vb8$nJc6Hd3@Fg5^Tz1&Qs0*"
	return pool[:n]
}

// passwordPath is one place where a password is created or changed. build
// returns a function that tries one new password; it may be called many
// times, and the policy is asked on each call.
type passwordPath struct {
	name  string
	build func(t *testing.T, policy ports.PasswordPolicy) func(password string) error
}

func passwordPaths() []passwordPath {
	ctx := context.Background()
	return []passwordPath{
		{name: "signup", build: func(t *testing.T, policy ports.PasswordPolicy) func(string) error {
			f := newSignupFixture(t)
			f.svc.WithPasswordPolicy(policy)
			n := 0
			return func(password string) error {
				n++ // a fresh IP and email per try keeps the rate limits out of the way
				in := ownerSignup(fmt.Sprintf("signup%d@example.test", n))
				in.IP = fmt.Sprintf("203.0.113.%d", n)
				in.Password = password
				return f.svc.Signup(ctx, in)
			}
		}},
		{name: "reset password", build: func(t *testing.T, policy ports.PasswordPolicy) func(string) error {
			f := newRecoveryFixture(t)
			f.svc.WithPasswordPolicy(policy)
			f.activeAccount()
			token := ""
			return func(password string) error {
				if token == "" {
					token = f.forgot(t)
				}
				err := f.svc.Reset(ctx, token, password)
				if err == nil {
					token = "" // used
				}
				return err
			}
		}},
		{name: "accept invitation", build: func(t *testing.T, policy ports.PasswordPolicy) func(string) error {
			f := newInvitationFixture(t)
			f.svc.WithPasswordPolicy(policy)
			token, n := "", 0
			return func(password string) error {
				if token == "" {
					n++
					if err := f.access.InviteWalker(ctx, accOwnerA, accPetA, fmt.Sprintf("paula%d@ex.com", n)); err != nil {
						t.Fatal(err)
					}
					token = tokenFrom(t, f.mail.last())
				}
				err := f.svc.Accept(ctx, token, password)
				if err == nil {
					token = "" // used
				}
				return err
			}
		}},
		{name: "admin creates user", build: func(t *testing.T, policy ports.PasswordPolicy) func(string) error {
			svc := services.NewUserService(newMemUsers(), secundary.NewValidationService(), ports.NoopAuditor{}).
				WithPasswordPolicy(policy)
			n := 0
			return func(password string) error {
				n++
				return svc.Create(ctx, domain.WithPlainPassword(domain.User{
					UserGeneric: authBaseDomain.NewUserGeneric("", "Ada", fmt.Sprintf("ada%d@ex.com", n), nil, false, true),
				}, password))
			}
		}},
		{name: "change own password", build: func(t *testing.T, policy ports.PasswordPolicy) func(string) error {
			repo := newMemUsers()
			repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("u1", "Ada", "ada@ex.com", nil, false, true)})
			svc := services.NewUserService(repo, passwordValidation{}, nil).WithPasswordPolicy(policy)
			return func(password string) error {
				return svc.ChangePassword(ctx, "u1", "CurrentHorse1", password)
			}
		}},
		{name: "first admin", build: func(t *testing.T, policy ports.PasswordPolicy) func(string) error {
			return func(password string) error {
				// A bootstrap runs once per installation: a fresh one per try.
				return services.NewAdminBootstrap(newMemUsers()).WithPasswordPolicy(policy).
					Run(ctx, "Admin", "admin@ex.com", password)
			}
		}},
	}
}

// settingsPolicy is the real SettingsService over an in-memory store, as the
// composition root wires it.
type settingsPolicy struct {
	svc   *services.SettingsService
	store *memSettings
}

func newSettingsPolicy() *settingsPolicy {
	store := &memSettings{current: domain.DefaultAppSettings()}
	return &settingsPolicy{svc: services.NewSettingsService(store, nil, false), store: store}
}

// set saves the minimum the way an admin does in Ajustes.
func (p *settingsPolicy) set(t *testing.T, minLength int) {
	t.Helper()
	patch := basePatch(p.store.current.Version)
	patch.PasswordMinLength = minPtr(minLength)
	if _, err := p.svc.Update(context.Background(), "admin", patch); err != nil {
		t.Fatalf("set minimum %d: %v", minLength, err)
	}
}

func wantWeak(t *testing.T, try func(string) error, runes int) {
	t.Helper()
	if err := try(policyPassword(runes)); !errors.Is(err, domain.ErrWeakPassword) {
		t.Fatalf("%d runes: err=%v, want ErrWeakPassword", runes, err)
	}
}

func wantAccepted(t *testing.T, try func(string) error, runes int) {
	t.Helper()
	if err := try(policyPassword(runes)); err != nil {
		t.Fatalf("%d runes: err=%v, want accepted", runes, err)
	}
}

// Every creation path asks the live setting on each call: an admin's change
// applies to the very next password, without building the service again.
func TestPasswordPolicy_EveryPathFollowsTheLiveMinimum(t *testing.T) {
	t.Parallel()
	for _, path := range passwordPaths() {
		path := path
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			policy := newSettingsPolicy()
			try := path.build(t, policy.svc)

			policy.set(t, 12)
			wantWeak(t, try, 11)
			wantAccepted(t, try, 12)

			// Raised: a length that was valid a moment ago is now rejected.
			policy.set(t, 14)
			wantWeak(t, try, 12)
			wantWeak(t, try, 13)

			// Lowered: the floor of 8 is enough again.
			policy.set(t, 8)
			wantWeak(t, try, 7)
			wantAccepted(t, try, 8)
		})
	}
}

// Nothing saved, an unreadable settings row or no policy at all: 8.
func TestPasswordPolicy_DefaultsToEight(t *testing.T) {
	t.Parallel()
	policies := map[string]func() ports.PasswordPolicy{
		"nothing saved": func() ports.PasswordPolicy { return newSettingsPolicy().svc },
		"unreadable settings": func() ports.PasswordPolicy {
			return services.NewSettingsService(&memSettings{err: errors.New("settings down")}, nil, false)
		},
		"no policy": func() ports.PasswordPolicy { return nil },
	}
	for _, path := range passwordPaths() {
		for name, policy := range policies {
			path, name, policy := path, name, policy
			t.Run(path.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				try := path.build(t, policy())
				wantWeak(t, try, 7)
				wantAccepted(t, try, 8)
			})
		}
	}
}

// The minimum applies to new passwords only: raising it does not lock out a
// user whose current password is shorter.
func TestPasswordPolicy_RaisedMinimumKeepsTheCurrentShortPasswordUsable(t *testing.T) {
	t.Parallel()
	policy := newSettingsPolicy()
	policy.set(t, 20)
	repo := newMemUsers()
	repo.put(domain.User{UserGeneric: authBaseDomain.NewUserGeneric("u1", "Ada", "ada@ex.com", nil, false, true)})
	svc := services.NewUserService(repo, passwordValidation{}, nil).WithPasswordPolicy(policy.svc)
	// "CurrentHorse1" (13 runes) still proves who the user is.
	if err := svc.ChangePassword(context.Background(), "u1", "CurrentHorse1", policyPassword(20)); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if repo.passwordHash != "new:"+policyPassword(20) {
		t.Fatalf("password hash = %q", repo.passwordHash)
	}
}
