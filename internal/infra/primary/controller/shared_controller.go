package controller

import (
	"errors"
	"net/http"

	authBaseCore "github.com/WilsonSayago/authBase/v4/core"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	sharedin "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/shared"
	sharedout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/shared"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/ginadapter"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// SharedController exposes the pets shared with vets and walkers, through
// whitelist DTOs built from access.Fields, and the walker comments. Owners
// use /v1/pets; on /v1/shared they get 404, like any pet without an active
// access of the caller.
type SharedController struct {
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context]
	shared        core.SharedUseCase
	vaccines      core.VetVaccineUseCase
	dewormings    core.VetVaccineUseCase
	consultations core.VetConsultationUseCase
	history       core.HistoryUseCase
	r             *gin.Engine
}

func NewSharedController(
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context],
	shared core.SharedUseCase,
	r *gin.Engine,
) *SharedController {
	return &SharedController{authorization: authorization, shared: shared, r: r}
}

// WithVaccines adds the routes of the vaccine doses vets sign on their patients.
func (sc *SharedController) WithVaccines(vaccines core.VetVaccineUseCase) *SharedController {
	sc.vaccines = vaccines
	return sc
}

// WithDewormings adds the routes of the dewormings vets sign on their
// patients (/v1/shared/pets/{id}/dewormings, photo only). uc must be the
// deworming use case.
func (sc *SharedController) WithDewormings(uc core.VetVaccineUseCase) *SharedController {
	sc.dewormings = uc
	return sc
}

// WithConsultations adds the routes of the consultations vets read and sign
// on their patients (/v1/shared/pets/{id}/consultations and attachments).
func (sc *SharedController) WithConsultations(uc core.VetConsultationUseCase) *SharedController {
	sc.consultations = uc
	return sc
}

// WithHistory adds the vet's medical history timeline
// (/v1/shared/pets/{id}/history).
func (sc *SharedController) WithHistory(uc core.HistoryUseCase) *SharedController {
	sc.history = uc
	return sc
}

func (sc *SharedController) RunController() {
	if sc.shared == nil {
		return
	}
	shared := sc.r.Group("/v1/shared/pets")
	shared.Use(ginadapter.Middleware(sc.authorization.AuthorizeJWT()))
	{
		shared.GET("", sc.ListMine())
		shared.GET("/:id", sc.GetPet())
		shared.GET("/:id/photo", sc.GetPhoto())
		shared.POST("/:id/comments", sc.AddComment())
		if sc.vaccines != nil {
			sc.registerDoseRoutes(shared, sc.vaccines, vaccineRoutes)
		}
		if sc.dewormings != nil {
			sc.registerDoseRoutes(shared, sc.dewormings, dewormingRoutes)
		}
		if sc.consultations != nil {
			sc.registerConsultationRoutes(shared)
		}
		if sc.history != nil {
			shared.GET("/:id/history", sc.PageHistory())
		}
	}
	owner := sc.r.Group("/v1/pets/:id/comments")
	owner.Use(ginadapter.Middleware(sc.authorization.AuthorizeJWT()))
	{
		owner.GET("", sc.ListComments())
	}
}

// ListMine godoc
// @Summary List the pets shared with me
// @Description A vet's patients or a walker's walks: pets with an active access of the caller. A suspended vet gets an empty list; owners get 404.
// @Tags Shared
// @Security BearerAuth
// @Produce json
// @Success 200 {object} dto.ResponseDto{data=[]sharedout.PetSummary}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets [get]
func (sc *SharedController) ListMine() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		views, err := sc.shared.ListMine(c.Request.Context(), actor.GetId())
		if err != nil {
			writeSharedError(c, err)
			return
		}
		out := make([]sharedout.PetSummary, 0, len(views))
		for _, v := range views {
			out = append(out, sharedout.NewPetSummary(v.Pet, v.Kind))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: out})
	}
}

// GetPet godoc
// @Summary Get a pet shared with me
// @Description Only the fields the caller's account type may see. 404 without an active access, for a suspended vet and for owners.
// @Tags Shared
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=sharedout.PetResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id} [get]
func (sc *SharedController) GetPet() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		view, err := sc.shared.GetPet(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeSharedError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: sharedout.NewPetResponse(view.Pet, view.Kind)})
	}
}

// GetPhoto godoc
// @Summary Get the photo of a pet shared with me
// @Description 404 without an active access, for a suspended vet, for owners and when the pet has no photo. Not cached, so a revoked access stops showing it at once.
// @Tags Shared
// @Security BearerAuth
// @Produce image/jpeg
// @Produce image/png
// @Param id path string true "Pet ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/photo [get]
func (sc *SharedController) GetPhoto() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		photo, err := sc.shared.GetPhoto(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeSharedError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, photo.ContentType, photo.Data)
	}
}

// AddComment godoc
// @Summary Leave a comment on a pet I walk
// @Description Walkers with an active access only (404 otherwise). The body is trimmed and holds 1 to 500 characters; at most 20 comments per pet per day (Chile time), 409 beyond that. The owner gets a bell notice, no email.
// @Tags Shared
// @Security BearerAuth
// @Accept json
// @Param id path string true "Pet ID"
// @Param body body sharedin.CommentRequest true "Comment"
// @Success 204
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/comments [post]
func (sc *SharedController) AddComment() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		var req sharedin.CommentRequest
		if !httpapi.BindAndWrite(c, &req) {
			return
		}
		if err := sc.shared.AddComment(c.Request.Context(), actor.GetId(), c.Param("id"), req.Body); err != nil {
			writeSharedError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// ListComments godoc
// @Summary List the walker comments on one of my pets
// @Description Comments of the last 30 days, newest first, at most 50. walkerName is the name stored with each comment.
// @Tags Shared
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=[]sharedout.CommentResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/comments [get]
func (sc *SharedController) ListComments() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		comments, err := sc.shared.ListComments(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeSharedError(c, err)
			return
		}
		out := make([]sharedout.CommentResponse, 0, len(comments))
		for _, cm := range comments {
			out = append(out, sharedout.NewCommentResponse(cm))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: out})
	}
}

func writeSharedError(c *gin.Context, err error) {
	requestID := httpapi.RequestID(c)
	var invalid *domain.PetValidationError
	switch {
	case errors.As(err, &invalid):
		fields := make([]httpapi.FieldError, 0, len(invalid.Issues))
		for _, issue := range invalid.Issues {
			fields = append(fields, httpapi.FieldError{Field: issue.Field, Code: issue.Code})
		}
		httpapi.WriteProblem(c, httpapi.Validation("Request contains invalid fields", requestID, fields))
	case errors.Is(err, domain.ErrCommentLimit):
		httpapi.WriteProblem(c, httpapi.Conflict("The daily comment limit for this pet was reached", requestID))
	default:
		httpapi.WriteProblem(c, httpapi.MapError(err, requestID))
	}
}
