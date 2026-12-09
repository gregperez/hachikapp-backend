package access

import (
	"testing"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

func TestCan_Matrix(t *testing.T) {
	o, v, w := domain.AccountOwner, domain.AccountVet, domain.AccountWalker
	rows := []struct {
		c       Capability
		o, v, w bool
	}{
		{ViewBase, true, true, true},
		{ViewChip, true, true, false},
		{ViewAddress, true, false, false},
		{ViewOwnerPhone, true, false, true},
		{ViewVaccines, true, true, false},
		{RegisterSignedVaccine, false, true, false},
		{EditOwnUnsignedDoses, true, false, false},
		{EditSignedDoses, false, true, false},
		{ViewDewormings, true, true, false},
		{RegisterSignedDeworming, false, true, false},
		{EditOwnUnsignedDewormings, true, false, false},
		{EditSignedDewormings, false, true, false},
		{ViewHistory, true, true, false},
		{RegisterSignedConsultation, false, true, false},
		{EditOwnUnsignedConsultations, true, false, false},
		{EditSignedConsultations, false, true, false},
		{PostComment, false, false, true},
		{EditPetBase, true, false, false},
	}
	if len(rows) != len(AllCapabilities()) {
		t.Fatalf("matrix covers %d capabilities, policy defines %d", len(rows), len(AllCapabilities()))
	}
	for _, r := range rows {
		for _, tc := range []struct {
			t    domain.AccountType
			want bool
		}{{o, r.o}, {v, r.v}, {w, r.w}} {
			if got := Can(tc.t, r.c); got != tc.want {
				t.Errorf("Can(%s,%s)=%v want %v", tc.t, r.c, got, tc.want)
			}
		}
	}
}

func TestCan_UnknownDeniesAll(t *testing.T) {
	if Can("admin", ViewBase) || Can(domain.AccountOwner, "nope") {
		t.Fatal("unknown type or capability must be denied")
	}
}

func TestFields_VetHasNoAddressOrPhones(t *testing.T) {
	f := Fields(domain.AccountVet)
	if f.Address || f.Comuna || f.OwnerPhones || f.SecondOwner {
		t.Fatalf("vet must not see address/comuna/phones/second owner: %+v", f)
	}
	if !f.Chip || !f.Surgeries || !f.Weight || !f.BirthDate || !f.Vaccines || !f.Dewormings || !f.History || !f.OwnerName || !f.Photo {
		t.Fatalf("vet must see chip, surgeries, weight, birth date, vaccines, dewormings, history, owner name: %+v", f)
	}
}

func TestFields_WalkerHasNoChipOrAddress(t *testing.T) {
	f := Fields(domain.AccountWalker)
	if f.Chip || f.Address || f.Comuna || f.Surgeries || f.Weight || f.PublicVisibility || f.Vaccines || f.Dewormings || f.History {
		t.Fatalf("walker must not see chip/address/comuna/surgeries/weight/visibility/vaccines/dewormings/history: %+v", f)
	}
	if !f.Photo || !f.Traits || !f.OwnerName || !f.OwnerPhones || !f.SecondOwner {
		t.Fatalf("walker must see photo, traits, owner name, phones, second owner: %+v", f)
	}
}

func TestFields_OwnerSeesEverythingUnknownNothing(t *testing.T) {
	if Fields(domain.AccountOwner) != (FieldSet{true, true, true, true, true, true, true, true, true, true, true, true, true, true, true}) {
		t.Fatal("owner must see everything")
	}
	if Fields("x") != (FieldSet{}) {
		t.Fatal("unknown type must see nothing")
	}
}

// Each deworming capability is granted exactly like its vaccine equivalent.
func TestCan_DewormingsMirrorVaccines(t *testing.T) {
	pairs := map[Capability]Capability{
		ViewDewormings:            ViewVaccines,
		RegisterSignedDeworming:   RegisterSignedVaccine,
		EditOwnUnsignedDewormings: EditOwnUnsignedDoses,
		EditSignedDewormings:      EditSignedDoses,
	}
	for _, typ := range []domain.AccountType{domain.AccountOwner, domain.AccountVet, domain.AccountWalker} {
		for d, v := range pairs {
			if Can(typ, d) != Can(typ, v) {
				t.Errorf("%s: %s=%v but %s=%v", typ, d, Can(typ, d), v, Can(typ, v))
			}
		}
		if f := Fields(typ); f.Dewormings != f.Vaccines {
			t.Errorf("%s: Dewormings=%v Vaccines=%v", typ, f.Dewormings, f.Vaccines)
		}
	}
}

// Each medical history capability is granted exactly like its vaccine equivalent.
func TestCan_HistoryMirrorsVaccines(t *testing.T) {
	pairs := map[Capability]Capability{
		ViewHistory:                  ViewVaccines,
		RegisterSignedConsultation:   RegisterSignedVaccine,
		EditOwnUnsignedConsultations: EditOwnUnsignedDoses,
		EditSignedConsultations:      EditSignedDoses,
	}
	for _, typ := range []domain.AccountType{domain.AccountOwner, domain.AccountVet, domain.AccountWalker} {
		for h, v := range pairs {
			if Can(typ, h) != Can(typ, v) {
				t.Errorf("%s: %s=%v but %s=%v", typ, h, Can(typ, h), v, Can(typ, v))
			}
		}
		if f := Fields(typ); f.History != f.Vaccines {
			t.Errorf("%s: History=%v Vaccines=%v", typ, f.History, f.Vaccines)
		}
	}
	for h := range pairs {
		if Can(domain.AccountWalker, h) {
			t.Errorf("walker must not hold %s", h)
		}
	}
}
