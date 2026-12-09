// Package access holds the single permission policy for pet profiles:
// which capabilities and which fields each account type gets.
package access

import "github.com/gregperez/hachikapp-backend/internal/core/domain"

// Capability is something an account type may do. The signed-dose capability
// is type-level only; ownership of the signature and active access are
// checked by the access service.
type Capability string

const (
	ViewBase              Capability = "view_base"
	ViewChip              Capability = "view_chip"
	ViewAddress           Capability = "view_address"
	ViewOwnerPhone        Capability = "view_owner_phone"
	ViewVaccines          Capability = "view_vaccines"
	RegisterSignedVaccine Capability = "register_signed_vaccine"
	EditOwnUnsignedDoses  Capability = "edit_own_unsigned_doses"
	EditSignedDoses       Capability = "edit_signed_doses"
	PostComment           Capability = "post_comment"
	EditPetBase           Capability = "edit_pet_base"
)

// Deworming capabilities mirror the vaccine ones above, grant for grant.
const (
	ViewDewormings            Capability = "view_dewormings"
	RegisterSignedDeworming   Capability = "register_signed_deworming"
	EditOwnUnsignedDewormings Capability = "edit_own_unsigned_dewormings"
	EditSignedDewormings      Capability = "edit_signed_dewormings"
)

// Medical history capabilities mirror the vaccine ones above, grant for grant.
// ViewHistory covers the whole timeline: consultations, vaccines and dewormings.
const (
	ViewHistory                  Capability = "view_history"
	RegisterSignedConsultation   Capability = "register_signed_consultation"
	EditOwnUnsignedConsultations Capability = "edit_own_unsigned_consultations"
	EditSignedConsultations      Capability = "edit_signed_consultations"
)

var capabilities = map[domain.AccountType]map[Capability]bool{
	domain.AccountOwner: {
		ViewBase: true, ViewChip: true, ViewAddress: true, ViewOwnerPhone: true,
		ViewVaccines: true, EditOwnUnsignedDoses: true, EditPetBase: true,
		ViewDewormings: true, EditOwnUnsignedDewormings: true,
		ViewHistory: true, EditOwnUnsignedConsultations: true,
	},
	domain.AccountVet: {
		ViewBase: true, ViewChip: true, ViewVaccines: true,
		RegisterSignedVaccine: true, EditSignedDoses: true,
		ViewDewormings: true, RegisterSignedDeworming: true, EditSignedDewormings: true,
		ViewHistory: true, RegisterSignedConsultation: true, EditSignedConsultations: true,
	},
	domain.AccountWalker: {
		ViewBase: true, ViewOwnerPhone: true, PostComment: true,
	},
}

// AllCapabilities lists every capability the policy knows.
func AllCapabilities() []Capability {
	return []Capability{
		ViewBase, ViewChip, ViewAddress, ViewOwnerPhone, ViewVaccines,
		RegisterSignedVaccine, EditOwnUnsignedDoses, EditSignedDoses,
		ViewDewormings, RegisterSignedDeworming, EditOwnUnsignedDewormings,
		EditSignedDewormings, ViewHistory, RegisterSignedConsultation,
		EditOwnUnsignedConsultations, EditSignedConsultations, PostComment, EditPetBase,
	}
}

// Can reports whether the account type holds the capability. Unknown types
// and capabilities are denied.
func Can(t domain.AccountType, c Capability) bool {
	return capabilities[t][c]
}

// FieldSet is the allowlist of pet/owner fields a view may expose.
type FieldSet struct {
	Photo            bool
	Traits           bool // traits, allergies, conditions, temperament
	Chip             bool
	Address          bool
	Comuna           bool
	OwnerName        bool
	OwnerPhones      bool // primary and alternate
	SecondOwner      bool // name and phone
	Vaccines         bool
	Dewormings       bool
	History          bool // medical history timeline
	Surgeries        bool
	Weight           bool
	BirthDate        bool
	PublicVisibility bool
}

var fields = map[domain.AccountType]FieldSet{
	domain.AccountOwner: {
		Photo: true, Traits: true, Chip: true, Address: true, Comuna: true,
		OwnerName: true, OwnerPhones: true, SecondOwner: true, Vaccines: true,
		Dewormings: true, History: true, Surgeries: true, Weight: true, BirthDate: true, PublicVisibility: true,
	},
	domain.AccountVet: {
		Photo: true, Traits: true, Chip: true, OwnerName: true, Vaccines: true,
		Dewormings: true, History: true, Surgeries: true, Weight: true, BirthDate: true,
	},
	domain.AccountWalker: {
		Photo: true, Traits: true, OwnerName: true, OwnerPhones: true, SecondOwner: true,
	},
}

// Fields returns the field allowlist for the account type (empty if unknown).
func Fields(t domain.AccountType) FieldSet {
	return fields[t]
}

// ManagesOwnPets reports whether the account type may create and manage its
// own pets (owner routes such as POST /v1/pets). Only owners may: vets and
// walkers reach pets only through an access grant. Admins are owner accounts
// with an admin role, so they keep owner routes.
func ManagesOwnPets(t domain.AccountType) bool {
	return t == domain.AccountOwner
}
