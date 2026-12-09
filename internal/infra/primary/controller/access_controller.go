package controller

import (
	"errors"
	"net/http"
	"time"

	authBaseCore "github.com/WilsonSayago/authBase/v4/core"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	accin "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/access"
	accout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/access"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/ginadapter"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// Acknowledgements are fixed: the chip one must read the same with 0, 1 or N matches.
const (
	chipRequestAck = "Si el chip existe, avisamos a sus dueños."
	tagRequestAck  = "Solicitud enviada al dueño."
)

// AccessController exposes vet access requests, walker invitations and the
// owner's review of who can see a pet. Permissions live in the use case: a
// foreign pet or access answers 404.
type AccessController struct {
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context]
	access        core.AccessUseCase
	limiter       ports.LoginLimiter
	r             *gin.Engine
}

// NewAccessController builds the controller. limiter enforces
// ports.AccessChipLookupLimit per vet and ports.AccessWalkerInviteLimit per
// owner; nil disables the quotas (tests only).
func NewAccessController(
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context],
	access core.AccessUseCase,
	limiter ports.LoginLimiter,
	r *gin.Engine,
) *AccessController {
	return &AccessController{authorization: authorization, access: access, limiter: limiter, r: r}
}

func (ac *AccessController) RunController() {
	if ac.access == nil {
		return
	}
	requests := ac.r.Group("/v1/access")
	requests.Use(ginadapter.Middleware(ac.authorization.AuthorizeJWT()))
	{
		requests.POST("/requests/by-chip", ac.RequestByChip())
		requests.POST("/requests/by-tag", ac.RequestByTag())
		requests.POST("/:aid/approve", ac.Approve())
		requests.POST("/:aid/reject", ac.Reject())
		requests.DELETE("/:aid", ac.Revoke())
	}
	pets := ac.r.Group("/v1/pets/:id/access")
	pets.Use(ginadapter.Middleware(ac.authorization.AuthorizeJWT()))
	{
		pets.GET("", ac.ListForPet())
		pets.POST("/walkers", ac.InviteWalker())
	}
}

// RequestByChip godoc
// @Summary Request access to the pets with a chip number
// @Description Verified vets only. Opens one request per pet with that chip; each owner decides for their own pet. The answer is the same whether 0, 1 or several pets matched; pets that rejected this vet in the last 30 days are skipped silently. 10 requests per hour per vet.
// @Tags Access
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body accin.ChipRequest true "Chip number"
// @Success 202 {object} dto.ResponseDto{data=accout.RequestAck}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Failure 429 {object} httpapi.Problem
// @Router /v1/access/requests/by-chip [post]
func (ac *AccessController) RequestByChip() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(ac.authorization, c)
		if !ok {
			return
		}
		if !allowRate(c, ac.limiter, ports.AccessChipLookupLimit, actor.GetId(), "Too many chip requests, try again later") {
			return
		}
		var req accin.ChipRequest
		if !httpapi.BindAndWrite(c, &req) {
			return
		}
		if err := ac.access.RequestByChip(c.Request.Context(), actor.GetId(), req.Chip); err != nil {
			writeAccessError(c, err)
			return
		}
		writeRequestAck(c, chipRequestAck)
	}
}

// RequestByTag godoc
// @Summary Request access to the pet behind a tag
// @Description Verified vets only. Takes the code of the scanned tag. An existing pending or active access is not duplicated. 404 for an unknown or inactive code; 409 within 30 days of a rejection for that pet.
// @Tags Access
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body accin.TagRequest true "Tag code"
// @Success 202 {object} dto.ResponseDto{data=accout.RequestAck}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/access/requests/by-tag [post]
func (ac *AccessController) RequestByTag() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(ac.authorization, c)
		if !ok {
			return
		}
		var req accin.TagRequest
		if !httpapi.BindAndWrite(c, &req) {
			return
		}
		if err := ac.access.RequestByTag(c.Request.Context(), actor.GetId(), req.Code); err != nil {
			writeAccessError(c, err)
			return
		}
		writeRequestAck(c, tagRequestAck)
	}
}

// ListForPet godoc
// @Summary List who has access to one of my pets
// @Description Pending vet requests and active vet and walker accesses.
// @Tags Access
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=[]accout.AccessResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/access [get]
func (ac *AccessController) ListForPet() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(ac.authorization, c)
		if !ok {
			return
		}
		entries, err := ac.access.ListForPet(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeAccessError(c, err)
			return
		}
		out := make([]accout.AccessResponse, 0, len(entries))
		for _, e := range entries {
			out = append(out, toAccessResponse(e))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: out})
	}
}

// InviteWalker godoc
// @Summary Give a walker access to one of my pets
// @Description An email that already belongs to a walker gets access at once. A new email gets a walker account and an invitation to create its password (503 while invitations are unavailable). An email of another account type, or of a walker account an administrator deactivated, answers 409. A walker who has not accepted an earlier invitation gets a fresh link (older links stop working). 20 invitations per hour per owner.
// @Tags Access
// @Security BearerAuth
// @Accept json
// @Param id path string true "Pet ID"
// @Param body body accin.InviteWalkerRequest true "Walker email"
// @Success 204
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Failure 429 {object} httpapi.Problem
// @Failure 503 {object} httpapi.Problem
// @Router /v1/pets/{id}/access/walkers [post]
func (ac *AccessController) InviteWalker() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(ac.authorization, c)
		if !ok {
			return
		}
		if !allowRate(c, ac.limiter, ports.AccessWalkerInviteLimit, actor.GetId(), "Too many invitations, try again later") {
			return
		}
		var req accin.InviteWalkerRequest
		if !httpapi.BindAndWrite(c, &req) {
			return
		}
		if err := ac.access.InviteWalker(c.Request.Context(), actor.GetId(), c.Param("id"), req.Email); err != nil {
			writeAccessError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// Approve godoc
// @Summary Approve a vet's access request to one of my pets
// @Description The approved vet sees the pet's vaccines, dewormings and medical history (the owner's entries included) and may record signed ones. 409 while the vet is suspended (verification withdrawn); the request can still be rejected.
// @Tags Access
// @Security BearerAuth
// @Param aid path string true "Access ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/access/{aid}/approve [post]
func (ac *AccessController) Approve() gin.HandlerFunc { return ac.decide(true) }

// Reject godoc
// @Summary Reject a vet's access request to one of my pets
// @Description The same vet cannot request that pet again for 30 days.
// @Tags Access
// @Security BearerAuth
// @Param aid path string true "Access ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/access/{aid}/reject [post]
func (ac *AccessController) Reject() gin.HandlerFunc { return ac.decide(false) }

func (ac *AccessController) decide(approve bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(ac.authorization, c)
		if !ok {
			return
		}
		if err := ac.access.Decide(c.Request.Context(), actor.GetId(), c.Param("aid"), approve); err != nil {
			writeAccessError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// Revoke godoc
// @Summary Remove an active access to one of my pets
// @Description Takes effect immediately. Doses and consultations signed by a vet stay on the record; once the vet loses the access, the owner may delete its signed consultations.
// @Tags Access
// @Security BearerAuth
// @Param aid path string true "Access ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/access/{aid} [delete]
func (ac *AccessController) Revoke() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(ac.authorization, c)
		if !ok {
			return
		}
		if err := ac.access.Revoke(c.Request.Context(), actor.GetId(), c.Param("aid")); err != nil {
			writeAccessError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func writeRequestAck(c *gin.Context, message string) {
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusAccepted, dto.ResponseDto{Status: http.StatusAccepted, Message: "Accepted", Data: accout.RequestAck{Message: message}})
}

func writeAccessError(c *gin.Context, err error) {
	requestID := httpapi.RequestID(c)
	var invalid *domain.PetValidationError
	switch {
	case errors.As(err, &invalid):
		fields := make([]httpapi.FieldError, 0, len(invalid.Issues))
		for _, issue := range invalid.Issues {
			fields = append(fields, httpapi.FieldError{Field: issue.Field, Code: issue.Code})
		}
		httpapi.WriteProblem(c, httpapi.Validation("Request contains invalid fields", requestID, fields))
	case errors.Is(err, domain.ErrVetNotVerified):
		httpapi.WriteProblem(c, httpapi.Forbidden("Only verified vets can request access to a pet", requestID))
	case errors.Is(err, domain.ErrVetSuspended):
		httpapi.WriteProblem(c, httpapi.Conflict("The vet is suspended; the request cannot be approved now", requestID))
	case errors.Is(err, domain.ErrAccessCooldown):
		httpapi.WriteProblem(c, httpapi.Conflict("The owner rejected a recent request for this pet; try again later", requestID))
	case errors.Is(err, domain.ErrEmailOtherAccountType):
		httpapi.WriteProblem(c, httpapi.Conflict("This email already belongs to another account type", requestID))
	case errors.Is(err, domain.ErrInvitedAccountDisabled):
		httpapi.WriteProblem(c, httpapi.Conflict("This walker account is deactivated and cannot be invited", requestID))
	case errors.Is(err, domain.ErrInvitationsUnavailable):
		httpapi.WriteProblem(c, httpapi.ServiceUnavailable("Walker invitations are not available yet", requestID))
	default:
		httpapi.WriteProblem(c, httpapi.MapError(err, requestID))
	}
}

func toAccessResponse(e domain.AccessEntry) accout.AccessResponse {
	out := accout.AccessResponse{
		ID:          e.Access.ID,
		Kind:        string(e.Access.Kind),
		Status:      string(e.Access.Status),
		Name:        e.Name,
		Clinic:      e.Clinic,
		Verified:    e.Verified,
		RequestedAt: e.Access.RequestedAt.UTC().Format(time.RFC3339),
	}
	if e.Access.DecidedAt != nil {
		out.DecidedAt = e.Access.DecidedAt.UTC().Format(time.RFC3339)
	}
	return out
}
