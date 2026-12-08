package shared

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// fullPet has every field filled, so an omitted key means the view dropped it.
func fullPet() domain.Pet {
	birth := time.Date(2021, 3, 14, 0, 0, 0, 0, time.UTC)
	weight := 12.5
	return domain.Pet{
		ID: "5b0b7a4e-3c1d-4f5e-8a9b-1c2d3e4f5a6b", OwnerID: "owner-1", HasPhoto: true,
		PhotoUpdatedAt: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		PetDetails: domain.PetDetails{
			Name: "Luna", Species: domain.PetSpeciesDog, Breed: "Mestizo", Color: "Café", Sex: domain.PetSexFemale,
			BirthDate: &birth, ChipNumber: "900123456789012", WeightKg: &weight, Size: domain.PetSizeMedium,
			DistinctiveFeatures: "Mancha blanca",
			Health: domain.PetHealth{Allergies: []string{"pollo"}, Surgeries: []string{"esterilización"},
				SpecialConditions: []string{"sordera"}, Temperament: "tranquila"},
			Owner: domain.PetOwnerContact{FullName: "Ana Pérez", Address: "Calle Falsa 123", Comuna: "Ñuñoa",
				Phone: "+56 9 1234 5678", PhoneAlt: "+56 9 8765 4321"},
			SecondOwner:      domain.PetSecondOwner{FullName: "Pedro Pérez", Phone: "+56 9 5555 0000"},
			PublicVisibility: domain.DefaultPetVisibility(),
		},
	}
}

// keys returns every object key of the JSON document, at any depth.
func keys(t *testing.T, v any) map[string]bool {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			for k, child := range n {
				out[k] = true
				walk(child)
			}
		case []any:
			for _, child := range n {
				walk(child)
			}
		}
	}
	walk(doc)
	return out
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSharedPet_VetViewJSONHasNoAddressComunaPhones(t *testing.T) {
	view := NewPetResponse(fullPet(), domain.AccountVet)
	got := keys(t, view)
	for k := range got {
		if strings.Contains(strings.ToLower(k), "phone") {
			t.Fatalf("vet view has phone key %q", k)
		}
	}
	for _, k := range []string{"address", "comuna", "secondOwner", "publicVisibility"} {
		if got[k] {
			t.Fatalf("vet view has forbidden key %q: %s", k, jsonText(t, view))
		}
	}
	text := jsonText(t, view)
	for _, v := range []string{"Calle Falsa", "Ñuñoa", "1234 5678", "8765 4321", "Pedro"} {
		if strings.Contains(text, v) {
			t.Fatalf("vet view leaks %q: %s", v, text)
		}
	}
	for _, k := range []string{"chipNumber", "surgeries", "weightKg", "birthDate", "fullName", "allergies", "photoUrl"} {
		if !got[k] {
			t.Fatalf("vet view misses %q: %s", k, text)
		}
	}
	if view.Owner == nil || view.Owner.FullName == nil || *view.Owner.FullName != "Ana Pérez" {
		t.Fatalf("vet owner = %+v", view.Owner)
	}

	summary := keys(t, NewPetSummary(fullPet(), domain.AccountVet))
	if !summary["chipNumber"] || summary["owner"] {
		t.Fatalf("vet summary keys = %v", summary)
	}
}

func TestSharedPet_WalkerViewJSONHasNoChipAddress(t *testing.T) {
	view := NewPetResponse(fullPet(), domain.AccountWalker)
	got := keys(t, view)
	text := jsonText(t, view)
	for _, k := range []string{"chipNumber", "address", "comuna", "surgeries", "weightKg", "publicVisibility", "birthDate"} {
		if got[k] {
			t.Fatalf("walker view has forbidden key %q: %s", k, text)
		}
	}
	for _, v := range []string{"900123456789012", "Calle Falsa", "Ñuñoa", "esterilización", "12.5", "2021-03-14"} {
		if strings.Contains(text, v) {
			t.Fatalf("walker view leaks %q: %s", v, text)
		}
	}
	for _, k := range []string{"phone", "phoneAlt", "fullName", "secondOwner", "allergies", "specialConditions", "temperament", "photoUrl"} {
		if !got[k] {
			t.Fatalf("walker view misses %q: %s", k, text)
		}
	}
	if view.SecondOwner == nil || view.SecondOwner.Phone != "+56 9 5555 0000" {
		t.Fatalf("walker second owner = %+v", view.SecondOwner)
	}

	summary := keys(t, NewPetSummary(fullPet(), domain.AccountWalker))
	if summary["chipNumber"] {
		t.Fatalf("walker summary has chipNumber: %v", summary)
	}
}

func TestSharedPet_UnknownKindShowsOnlyBase(t *testing.T) {
	got := keys(t, NewPetResponse(fullPet(), domain.AccountOwner+"x"))
	want := map[string]bool{"id": true, "kind": true, "name": true, "species": true}
	for k := range got {
		if !want[k] {
			t.Fatalf("unknown kind view has %q", k)
		}
	}
}

func TestSharedPet_WalkerWithoutSecondOwnerOmitsIt(t *testing.T) {
	pet := fullPet()
	pet.SecondOwner = domain.PetSecondOwner{}
	pet.HasPhoto = false
	got := keys(t, NewPetResponse(pet, domain.AccountWalker))
	if got["secondOwner"] || got["photoUrl"] {
		t.Fatalf("keys = %v", got)
	}
}
