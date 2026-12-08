package shared

// CommentRequest is the body of POST /v1/shared/pets/{id}/comments.
// @Description Walker comment. Trimmed; 1 to 500 characters. At most 20 per pet per day.
type CommentRequest struct {
	Body string `json:"body" example:"Paseo tranquilo, tomó agua al volver."`
}
