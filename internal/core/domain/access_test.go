package domain

import (
	"testing"
	"time"
)

func TestProfile_IsVerifiedVet(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name string
		p    Profile
		want bool
	}{
		{"verified vet", Profile{AccountType: AccountVet, VerifiedAt: &now}, true},
		{"unverified vet", Profile{AccountType: AccountVet}, false},
		{"verified walker is not a vet", Profile{AccountType: AccountWalker, VerifiedAt: &now}, false},
		{"owner", Profile{AccountType: AccountOwner}, false},
	}
	for _, c := range cases {
		if got := c.p.IsVerifiedVet(); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestAccessConstants(t *testing.T) {
	if AccountOwner != "owner" || AccountVet != "vet" || AccountWalker != "walker" {
		t.Fatal("unexpected account type values")
	}
	if AccessPending != "pending" || AccessActive != "active" || AccessRejected != "rejected" || AccessRevoked != "revoked" {
		t.Fatal("unexpected access status values")
	}
}
