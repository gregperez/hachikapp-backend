package petstore

import (
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/jackc/pgx/v5"
)

// Columns is the SELECT list that ScanRow expects, for stores that join pets.
const Columns = petColumns

// ScanRow decodes one row selected with Columns into a pet.
func ScanRow(row pgx.Row) (domain.Pet, error) {
	return scanPet(row)
}
