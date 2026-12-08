package access

import (
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

func TestManagesOwnPetsOnlyOwners(t *testing.T) {
	cases := map[domain.AccountType]bool{
		domain.AccountOwner: true, domain.AccountVet: false, domain.AccountWalker: false, "admin": false, "": false,
	}
	for kind, want := range cases {
		if got := ManagesOwnPets(kind); got != want {
			t.Errorf("ManagesOwnPets(%q)=%v want %v", kind, got, want)
		}
	}
}
