// Package shared holds the whitelist responses of the vet and walker views.
// Every field is copied only when access.Fields allows it for the viewer's
// account type; the owner's pet DTO is never reused, so a new pet field stays
// private until it is added here on purpose.
package shared

import (
	"fmt"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/access"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// PetSummary is one row of a vet's patients or a walker's walks.
// @Description A pet shared with the caller. chipNumber is present for vets only.
type PetSummary struct {
	ID         string  `json:"id" example:"5b0b7a4e-3c1d-4f5e-8a9b-1c2d3e4f5a6b"`
	Kind       string  `json:"kind" enums:"vet,walker" example:"vet"`
	Name       string  `json:"name" example:"Luna"`
	Species    string  `json:"species" enums:"dog,cat,other" example:"dog"`
	PhotoURL   string  `json:"photoUrl,omitempty" example:"/v1/shared/pets/5b0b7a4e-3c1d-4f5e-8a9b-1c2d3e4f5a6b/photo?v=1733650000000"`
	ChipNumber *string `json:"chipNumber,omitempty" example:"900123456789012"`
}

// PetResponse is one shared pet as a vet or walker sees it.
// @Description Vet: every pet field plus the owner's name; no address, comuna or phones. Walker: photo, traits, allergies, conditions, temperament, the owner's name and phones and the second owner; no chip, address, comuna, surgeries, weight, birth date or public visibility.
type PetResponse struct {
	ID                  string               `json:"id" example:"5b0b7a4e-3c1d-4f5e-8a9b-1c2d3e4f5a6b"`
	Kind                string               `json:"kind" enums:"vet,walker" example:"walker"`
	Name                string               `json:"name" example:"Luna"`
	Species             string               `json:"species" enums:"dog,cat,other" example:"dog"`
	PhotoURL            string               `json:"photoUrl,omitempty" example:"/v1/shared/pets/5b0b7a4e-3c1d-4f5e-8a9b-1c2d3e4f5a6b/photo?v=1733650000000"`
	Breed               *string              `json:"breed,omitempty" example:"Mestizo"`
	Color               *string              `json:"color,omitempty" example:"Café"`
	Sex                 *string              `json:"sex,omitempty" enums:"male,female,unknown" example:"female"`
	Size                *string              `json:"size,omitempty" enums:"small,medium,large,giant" example:"medium"`
	DistinctiveFeatures *string              `json:"distinctiveFeatures,omitempty" example:"Mancha blanca en el pecho"`
	BirthDate           *string              `json:"birthDate,omitempty" example:"2021-03-14"`
	ChipNumber          *string              `json:"chipNumber,omitempty" example:"900123456789012"`
	WeightKg            *float64             `json:"weightKg,omitempty" example:"12.5"`
	Health              *HealthResponse      `json:"health,omitempty"`
	Owner               *OwnerResponse       `json:"owner,omitempty"`
	SecondOwner         *SecondOwnerResponse `json:"secondOwner,omitempty"`
}

// HealthResponse holds the health data of a shared pet; surgeries are for vets only.
type HealthResponse struct {
	Allergies         []string  `json:"allergies"`
	SpecialConditions []string  `json:"specialConditions"`
	Temperament       string    `json:"temperament"`
	Surgeries         *[]string `json:"surgeries,omitempty"`
}

// OwnerResponse is the owner contact a shared view may show: the name, and
// the phones for walkers only.
type OwnerResponse struct {
	FullName *string `json:"fullName,omitempty" example:"Ana Pérez"`
	Phone    *string `json:"phone,omitempty" example:"+56 9 1234 5678"`
	PhoneAlt *string `json:"phoneAlt,omitempty" example:"+56 9 8765 4321"`
}

// SecondOwnerResponse is the optional second contact (walkers only).
type SecondOwnerResponse struct {
	FullName string `json:"fullName" example:"Pedro Pérez"`
	Phone    string `json:"phone" example:"+56 9 5555 0000"`
}

// NewPetSummary builds a list row with the fields kind may see.
func NewPetSummary(pet domain.Pet, kind domain.AccountType) PetSummary {
	f := access.Fields(kind)
	out := PetSummary{ID: pet.ID, Kind: string(kind), Name: pet.Name, Species: string(pet.Species)}
	if f.Photo {
		out.PhotoURL = photoURL(pet)
	}
	if f.Chip {
		out.ChipNumber = ptr(pet.ChipNumber)
	}
	return out
}

// NewPetResponse builds the shared view of pet with only the fields kind may see.
func NewPetResponse(pet domain.Pet, kind domain.AccountType) PetResponse {
	f := access.Fields(kind)
	out := PetResponse{ID: pet.ID, Kind: string(kind), Name: pet.Name, Species: string(pet.Species)}
	if f.Photo {
		out.PhotoURL = photoURL(pet)
	}
	if f.Traits {
		out.Breed = ptr(pet.Breed)
		out.Color = ptr(pet.Color)
		out.Sex = ptr(string(pet.Sex))
		out.Size = ptr(string(pet.Size))
		out.DistinctiveFeatures = ptr(pet.DistinctiveFeatures)
		out.Health = &HealthResponse{
			Allergies:         append([]string{}, pet.Health.Allergies...),
			SpecialConditions: append([]string{}, pet.Health.SpecialConditions...),
			Temperament:       pet.Health.Temperament,
		}
	}
	if f.Surgeries {
		if out.Health == nil {
			out.Health = &HealthResponse{Allergies: []string{}, SpecialConditions: []string{}}
		}
		surgeries := append([]string{}, pet.Health.Surgeries...)
		out.Health.Surgeries = &surgeries
	}
	if f.BirthDate {
		out.BirthDate = ptr(domain.FormatPetBirthDate(pet.BirthDate))
	}
	if f.Chip {
		out.ChipNumber = ptr(pet.ChipNumber)
	}
	if f.Weight && pet.WeightKg != nil {
		weight := *pet.WeightKg
		out.WeightKg = &weight
	}
	if f.OwnerName || f.OwnerPhones {
		out.Owner = &OwnerResponse{}
		if f.OwnerName {
			out.Owner.FullName = ptr(pet.Owner.FullName)
		}
		if f.OwnerPhones {
			out.Owner.Phone = ptr(pet.Owner.Phone)
			out.Owner.PhoneAlt = ptr(pet.Owner.PhoneAlt)
		}
	}
	if f.SecondOwner && !pet.SecondOwner.IsEmpty() {
		out.SecondOwner = &SecondOwnerResponse{FullName: pet.SecondOwner.FullName, Phone: pet.SecondOwner.Phone}
	}
	return out
}

func photoURL(pet domain.Pet) string {
	if !pet.HasPhoto {
		return ""
	}
	return fmt.Sprintf("/v1/shared/pets/%s/photo?v=%d", pet.ID, pet.PhotoUpdatedAt.UnixMilli())
}

func ptr[T any](v T) *T { return &v }

// CommentResponse is one walker comment as the pet's owner sees it.
// @Description walkerName is the name stored with the comment; it stays after the walker's account is deleted.
type CommentResponse struct {
	ID         string `json:"id" example:"7c9e6679-7425-40de-944b-e07fc1f90ae7"`
	WalkerName string `json:"walkerName" example:"Walter Paseos"`
	Body       string `json:"body" example:"Paseo tranquilo, tomó agua al volver."`
	CreatedAt  string `json:"createdAt" example:"2026-12-08T15:04:05Z"`
}

// NewCommentResponse builds the owner's view of a walker comment.
func NewCommentResponse(c domain.WalkerComment) CommentResponse {
	return CommentResponse{ID: c.ID, WalkerName: c.WalkerName, Body: c.Body, CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339)}
}
