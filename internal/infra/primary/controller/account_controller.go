package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/core/ports"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	accountin "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/account"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/publicconfig"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// accountAcceptedMessage is the one answer of signup, resend-verification and
// forgot-password, whatever the state of the email's account.
const accountAcceptedMessage = "Si el correo es válido, te enviamos instrucciones."

// AccountController serves public self-registration ("Crear cuenta"), email
// verification and password recovery. No route needs a session. Signup,
// verify-email and resend-verification exist only while signup is enabled;
// password recovery always does.
type AccountController struct {
	signup       core.SignupUseCase
	recovery     core.PasswordRecoveryUseCase
	signupSwitch ports.SignupSwitch
	policy       ports.PasswordPolicy
	limiter      ports.LoginLimiter
	origins      *ClientOriginResolver
	pepper       []byte
	r            *gin.Engine
}

// NewAccountController wires the routes. limiter holds the per-IP quotas of
// verify-email, resend-verification and reset-password (signup and
// forgot-password apply theirs in the services). pepper keys those per-IP
// buckets (client IPs are not kept in clear); it must not be empty.
// signupSwitch is asked on every request whether signup is open.
func NewAccountController(
	signup core.SignupUseCase,
	recovery core.PasswordRecoveryUseCase,
	signupSwitch ports.SignupSwitch,
	limiter ports.LoginLimiter,
	origins *ClientOriginResolver,
	pepper []byte,
	r *gin.Engine,
) *AccountController {
	if (signup != nil || recovery != nil) && len(pepper) == 0 {
		panic("account controller: pepper must not be empty")
	}
	if signup != nil && signupSwitch == nil {
		panic("account controller: signup switch is required")
	}
	return &AccountController{
		signup: signup, recovery: recovery, signupSwitch: signupSwitch,
		limiter: limiter, origins: origins, pepper: pepper, r: r,
	}
}

// WithPasswordPolicy sets where the public config reads the minimum password
// length, on every request; nil (the default) publishes
// domain.DefaultMinPasswordRunes.
func (ac *AccountController) WithPasswordPolicy(policy ports.PasswordPolicy) *AccountController {
	ac.policy = policy
	return ac
}

func (ac *AccountController) RunController() {
	if ac.signup == nil || ac.recovery == nil {
		return
	}
	ac.r.GET("/v1/public/config", ac.PublicConfig())
	ac.r.POST("/v1/auth/signup", ac.signupOnly, ac.Signup())
	ac.r.POST("/v1/auth/verify-email", tokenRouteHeaders, ac.signupOnly,
		ac.limitIP(ports.VerifyIPLimit), ac.VerifyEmail())
	ac.r.POST("/v1/auth/resend-verification", ac.signupOnly,
		ac.limitIP(ports.ResendIPLimit), ac.ResendVerification())
	ac.r.POST("/v1/auth/forgot-password", ac.ForgotPassword())
	ac.r.POST("/v1/auth/reset-password", tokenRouteHeaders,
		ac.limitIP(ports.ResetIPLimit), ac.ResetPassword())
}

// signupOnly answers 404, like a route that does not exist, while public
// signup is turned off.
func (ac *AccountController) signupOnly(c *gin.Context) {
	if !ac.signupSwitch.SignupEnabled(c.Request.Context()) {
		httpapi.WriteError(c, core.ErrSignupDisabled)
		return
	}
	c.Next()
}

func (ac *AccountController) limitIP(scope ports.LoginLimitScope) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !allowRate(c, ac.limiter, scope, domain.KeyedHash(ac.pepper, ac.clientIP(c)), publicRateLimitedDetail) {
			return
		}
		c.Next()
	}
}

// clientIP is never empty ("unknown" when the peer address is unusable), so
// the services' per-IP quotas always get a key.
func (ac *AccountController) clientIP(c *gin.Context) string {
	if ac.origins != nil {
		return ac.origins.Origin(c.Request)
	}
	return originString(remoteIP(c.Request.RemoteAddr))
}

func writeAccountAccepted(c *gin.Context) {
	httpapi.WriteOK(c, http.StatusAccepted, accountAcceptedMessage, nil)
}

// PublicConfig godoc
// @Summary Get the public configuration
// @Description No login. Settings the web front end needs before login, read on every request (never cached: Cache-Control no-store): signupEnabled tells whether public signup ("Crear cuenta") is offered right now (the Ajustes switch); passwordMinLength is the minimum password length in force (Ajustes, 8 to 64; 8 while unset or when the settings cannot be read), the same value the server applies to every new or changed password.
// @Tags Public
// @Produce json
// @Success 200 {object} dto.ResponseDto{data=publicconfig.PublicConfigResponse}
// @Router /v1/public/config [get]
func (ac *AccountController) PublicConfig() gin.HandlerFunc {
	return func(c *gin.Context) {
		// An admin can change either setting at any moment: never cache the answer.
		c.Header("Cache-Control", "no-store")
		ctx := c.Request.Context()
		passwordMin := domain.DefaultMinPasswordRunes
		if ac.policy != nil {
			passwordMin = ac.policy.MinLength(ctx)
		}
		c.JSON(http.StatusOK, dto.ResponseDto{
			Status:  http.StatusOK,
			Message: "Ok",
			Data: publicconfig.PublicConfigResponse{
				SignupEnabled:     ac.signupSwitch.SignupEnabled(ctx),
				PasswordMinLength: passwordMin,
			},
		})
	}
}

// Signup godoc
// @Summary Create an account (public signup)
// @Description No login. Creates an owner, vet or walker account pending its email verification and emails a single-use link <frontend>/verificar/<token> (24 h). The answer is the same 202 whether or not the email already has an account (an existing one gets an "account exists" notice or, while pending, a new link). 404 while public signup is off (Ajustes; SIGNUP_ENABLED is only the default). Rate limited: 5/hour per IP (429); 3/hour per email (still 202, nothing sent).
// @Tags Account
// @Accept json
// @Produce json
// @Param body body accountin.SignupRequest true "New account"
// @Success 202 {object} dto.ResponseDto
// @Failure 400 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem "Signup disabled"
// @Failure 422 {object} httpapi.Problem "Invalid fields or password outside the policy"
// @Failure 429 {object} httpapi.Problem
// @Router /v1/auth/signup [post]
func (ac *AccountController) Signup() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req accountin.SignupRequest
		if !bindPublic(c, &req) {
			return
		}
		err := ac.signup.Signup(c.Request.Context(), core.SignupInput{
			Name: req.Name, Email: req.Email, Password: req.Password,
			AccountType:      domain.AccountType(req.AccountType),
			ProfessionalName: req.ProfessionalName, Clinic: req.Clinic,
			IP: ac.clientIP(c),
		})
		if err != nil {
			httpapi.WriteError(c, err)
			return
		}
		writeAccountAccepted(c)
	}
}

// VerifyEmail godoc
// @Summary Verify an email address
// @Description No login. Activates the account of a verification token (from the link <frontend>/verificar/<token>; the token goes in the body, never in the URL). Unknown, used, expired or revoked tokens, and accounts an administrator deactivated, get the same 404. 404 while public signup is off (Ajustes; SIGNUP_ENABLED is only the default). Rate limited per IP (20/hour).
// @Tags Account
// @Accept json
// @Param body body accountin.VerifyEmailRequest true "Verification token"
// @Success 204
// @Failure 400 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem "Invalid or expired link, or signup disabled"
// @Failure 422 {object} httpapi.Problem
// @Failure 429 {object} httpapi.Problem
// @Router /v1/auth/verify-email [post]
func (ac *AccountController) VerifyEmail() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req accountin.VerifyEmailRequest
		if !bindPublic(c, &req) {
			return
		}
		if err := ac.signup.VerifyEmail(c.Request.Context(), req.Token); err != nil {
			httpapi.WriteError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// ResendVerification godoc
// @Summary Send a new verification link
// @Description No login. Emails a new verification link when the email has an account pending its verification (at most one per minute); the answer is the same 202 for any email. 404 while public signup is off (Ajustes; SIGNUP_ENABLED is only the default). Rate limited: 5/hour per IP (429); 3/hour per email (still 202, nothing sent).
// @Tags Account
// @Accept json
// @Produce json
// @Param body body accountin.EmailRequest true "Email"
// @Success 202 {object} dto.ResponseDto
// @Failure 400 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem "Signup disabled"
// @Failure 422 {object} httpapi.Problem
// @Failure 429 {object} httpapi.Problem
// @Router /v1/auth/resend-verification [post]
func (ac *AccountController) ResendVerification() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req accountin.EmailRequest
		if !bindPublic(c, &req) {
			return
		}
		if err := ac.signup.ResendVerification(c.Request.Context(), req.Email); err != nil {
			httpapi.WriteError(c, err)
			return
		}
		writeAccountAccepted(c)
	}
}

// ForgotPassword godoc
// @Summary Request a password reset link
// @Description No login. Emails a single-use link <frontend>/restablecer/<token> (1 h) when the email belongs to an active account; the answer is the same 202 for any email. Works whether public signup is on or off. Rate limited: 5/hour per IP (429); 3/hour per email (still 202, nothing sent).
// @Tags Account
// @Accept json
// @Produce json
// @Param body body accountin.EmailRequest true "Email"
// @Success 202 {object} dto.ResponseDto
// @Failure 400 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Failure 429 {object} httpapi.Problem
// @Router /v1/auth/forgot-password [post]
func (ac *AccountController) ForgotPassword() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req accountin.EmailRequest
		if !bindPublic(c, &req) {
			return
		}
		if err := ac.recovery.Forgot(c.Request.Context(), req.Email, ac.clientIP(c)); err != nil {
			httpapi.WriteError(c, err)
			return
		}
		writeAccountAccepted(c)
	}
}

// ResetPassword godoc
// @Summary Set a new password with a reset link
// @Description No login. Sets the password of the active account of a reset token (from the link <frontend>/restablecer/<token>; the token goes in the body) and closes all its sessions. Unknown, used, expired or revoked tokens, and accounts no longer active, get the same 404; a password outside the policy gets 422 and the link keeps working. Works whether public signup is on or off. Rate limited per IP (20/hour).
// @Tags Account
// @Accept json
// @Param body body accountin.ResetPasswordRequest true "Reset token and new password"
// @Success 204
// @Failure 400 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem "Invalid or expired link"
// @Failure 422 {object} httpapi.Problem "Password outside the policy"
// @Failure 429 {object} httpapi.Problem
// @Router /v1/auth/reset-password [post]
func (ac *AccountController) ResetPassword() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req accountin.ResetPasswordRequest
		if !bindPublic(c, &req) {
			return
		}
		if err := ac.recovery.Reset(c.Request.Context(), req.Token, req.Password); err != nil {
			httpapi.WriteError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}
