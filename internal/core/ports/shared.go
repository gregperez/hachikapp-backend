package ports

import (
	"context"
	"time"

	"github.com/gregperez/hachikapp-backend/internal/core/domain"
)

// SharedPort reads pets through a vet's or walker's active access and stores
// walker comments. A pet without an active access of the caller behaves as
// domain.ErrNotFound.
type SharedPort interface {
	// SharedPet returns the pet when userID holds an active access of kind on
	// it. Pending, rejected and revoked accesses never match.
	SharedPet(ctx context.Context, userID, petID string, kind domain.AccountType) (domain.Pet, error)
	// AddWalkerComment stores c when its walker holds an active walker access
	// on the pet and has left fewer than perDay comments on it since dayStart
	// (domain.ErrCommentLimit otherwise). The check and the insert are atomic
	// per (walker, pet). notify is called with the stored comment, the pet's
	// owner and name, and its notice is stored in the same transaction.
	AddWalkerComment(ctx context.Context, c domain.WalkerComment, dayStart time.Time, perDay int, notify CommentNotice) (domain.WalkerComment, error)
	// ListWalkerComments returns up to limit comments on the pet created at or
	// after since, newest first. The caller checks the pet's ownership.
	ListWalkerComments(ctx context.Context, petID string, since time.Time, limit int) ([]domain.WalkerComment, error)
}

// CommentNotice builds the notification stored with a walker comment, in the
// same transaction. nil means no notification.
type CommentNotice func(stored domain.WalkerComment, ownerID, petName string) *domain.NotificationDraft
