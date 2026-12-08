package controller

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/auth"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

const invitationInvalidDetail = "The invitation link is not valid or has expired"

// InvitationController serves the public acceptance of a walker invitation:
// the invited walker sets a password with the token from the email link.
type InvitationController struct {
	invitations core.InvitationUseCase
	limiter     ports.LoginLimiter
	origins     *ClientOriginResolver
	pepper      []byte
	r           *gin.Engine
}

// NewInvitationController wires the route. pepper keys the per-IP rate-limit
// buckets (client IPs are not kept in clear); it must not be empty.
func NewInvitationController(
	invitations core.InvitationUseCase,
	limiter ports.LoginLimiter,
	origins *ClientOriginResolver,
	pepper []byte,
	r *gin.Engine,
) *InvitationController {
	if invitations != nil && len(pepper) == 0 {
		panic("invitation controller: pepper must not be empty")
	}
	return &InvitationController{invitations: invitations, limiter: limiter, origins: origins, pepper: pepper, r: r}
}

func (ic *InvitationController) RunController() {
	if ic.invitations == nil {
		return
	}
	ic.r.POST("/v1/invitations/:token/accept", invitationHeaders, ic.Accept())
}

// invitationHeaders keeps the token out of caches and Referer headers.
func invitationHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Next()
}

// Accept godoc
// @Summary Accept a walker invitation
// @Description No login. Sets the password of the walker account created by an owner's invitation and activates it; the link works once and for 7 days. An unknown, expired or used token gets the same 404. Rate limited per IP (10/hour).
// @Tags Invitations
// @Accept json
// @Param token path string true "Token from the invitation link"
// @Param body body auth.AcceptInvitationRequest true "New password"
// @Success 204
// @Failure 400 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem "Unknown, expired or used invitation"
// @Failure 422 {object} httpapi.Problem "Password outside the policy"
// @Failure 429 {object} httpapi.Problem
// @Router /v1/invitations/{token}/accept [post]
func (ic *InvitationController) Accept() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !allowRate(c, ic.limiter, ports.InvitationAcceptLimit, domain.KeyedHash(ic.pepper, ic.clientIP(c)), publicRateLimitedDetail) {
			return
		}
		var req auth.AcceptInvitationRequest
		if !bindPublic(c, &req) {
			return
		}
		err := ic.invitations.Accept(c.Request.Context(), c.Param("token"), req.Password)
		switch {
		case err == nil:
			c.Status(http.StatusNoContent)
		case errors.Is(err, domain.ErrInvitationInvalid):
			httpapi.WriteProblem(c, httpapi.NotFound(invitationInvalidDetail, httpapi.RequestID(c)))
		default:
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
		}
	}
}

func (ic *InvitationController) clientIP(c *gin.Context) string {
	if ic.origins != nil {
		return ic.origins.Origin(c.Request)
	}
	return originString(remoteIP(c.Request.RemoteAddr))
}
