package appconfig_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config/appconfig"
	"github.com/gregperez/hachikapp-backend/internal/infra/secondary/passwordcheck"
)

// With the default minimum of 8 the default blocklist must stop the most
// common 8-14 character passwords, whatever their letter case.
func TestDefaultBlocklistRejectsCommonPasswordsAtTheDefaultMinimum(t *testing.T) {
	t.Parallel()
	checker := passwordcheck.NewOffline(appconfig.Defaults().Auth.PasswordBlocklist)
	ctx := context.Background()
	for _, common := range []string{
		"12345678", "password", "password1", "qwertyui", "iloveyou", "11111111",
		"Password1", "PASSWORD", "P@ssw0rd", "qwerty123", "1q2w3e4r", "abc12345",
		"sunshine", "football", "contraseña", "Contrasena1", "teamo123", "hachikapp",
		"  letmein123  ",
	} {
		if err := domain.ValidatePasswordMin(ctx, common, 8, checker); !errors.Is(err, domain.ErrWeakPassword) {
			t.Errorf("%q: err=%v, want ErrWeakPassword", common, err)
		}
	}
	for _, rare := range []string{"Vb8$nJc6", "tz1&Qs0*Hd3@"} {
		if err := domain.ValidatePasswordMin(ctx, rare, 8, checker); err != nil {
			t.Errorf("%q: err=%v, want accepted", rare, err)
		}
	}
}

// Every built-in entry can be a password at the lowest minimum (8) and is
// listed once after normalization.
func TestDefaultBlocklistEntriesAreUsefulAndUnique(t *testing.T) {
	t.Parallel()
	list := appconfig.Defaults().Auth.PasswordBlocklist
	if len(list) < 200 {
		t.Fatalf("built-in blocklist has %d entries, want a few hundred", len(list))
	}
	seen := map[string]bool{}
	for _, entry := range list {
		if n := utf8.RuneCountInString(entry); n < domain.MinPasswordRunesFloor || n > domain.MaxPasswordRunes {
			t.Errorf("%q has %d runes", entry, n)
		}
		key := strings.ToLower(strings.TrimSpace(entry))
		if key != entry {
			t.Errorf("%q is not stored lower-case and trimmed", entry)
		}
		if seen[key] {
			t.Errorf("%q is listed twice", entry)
		}
		seen[key] = true
	}
	// Defaults returns a copy: callers cannot change the built-in list.
	list[0] = "changed"
	if appconfig.Defaults().Auth.PasswordBlocklist[0] == "changed" {
		t.Fatal("Defaults shares the built-in list")
	}
}
