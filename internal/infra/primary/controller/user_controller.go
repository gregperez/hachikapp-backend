package controller

import (
	"fmt"
	"net/http"

	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/authz"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/config"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	users "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/users"
	userout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/users"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/ginadapter"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"

	authBaseCore "github.com/WilsonSayago/authBase/v4/core"
	authBaseDomain "github.com/WilsonSayago/authBase/v4/core/domain"
	"github.com/gin-gonic/gin"
)

type UserController struct {
	authorizationService authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context]
	userService          core.UserUseCase
	r                    *gin.Engine
	t                    config.ITranslate
}

func NewUserController(
	authorizationService authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context],
	userService core.UserUseCase,
	r *gin.Engine,
	t config.ITranslate,
) *UserController {
	return &UserController{
		authorizationService: authorizationService,
		userService:          userService,
		r:                    r,
		t:                    t,
	}
}

// GetUserControllerInstance is an alias for NewUserController.
//
// Deprecated: use NewUserController.
func GetUserControllerInstance(
	authorizationService authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context],
	userService core.UserUseCase,
	r *gin.Engine,
	t config.ITranslate,
) *UserController {
	return NewUserController(authorizationService, userService, r, t)
}

func (userC *UserController) RunController() {
	protected := userC.r.Group("/v1/users")
	protected.Use(ginadapter.Middleware(userC.authorizationService.AuthorizeJWT()))
	{
		protected.GET("/", ginadapter.Middleware(userC.authorizationService.PoliciesGuard(
			ginadapter.Handler(userC.GetAll()), nil, authz.EntityUsers, authz.Read)))
		protected.POST("/", ginadapter.Middleware(userC.authorizationService.PoliciesGuard(
			ginadapter.Handler(userC.Create()), nil, authz.EntityUsers, authz.Create)))

		// Own-profile routes before /:id.
		protected.GET("/me", userC.FindFullById())
		protected.PUT("/me", userC.UpdateOwnProfile())
		protected.PUT("/me/password", userC.ChangePassword())
		protected.GET("/full-info", userC.FindFullById())

		protected.GET("/:id", ginadapter.Middleware(userC.authorizationService.PoliciesGuard(
			ginadapter.Handler(userC.GetById()), nil, authz.EntityUsers, authz.Read)))
		protected.PUT("/:id", ginadapter.Middleware(userC.authorizationService.PoliciesGuard(
			ginadapter.Handler(userC.AdminUpdate()), nil, authz.EntityUsers, authz.Update)))
		protected.PUT("/:id/change-status", ginadapter.Middleware(userC.authorizationService.PoliciesGuard(
			ginadapter.Handler(userC.ChangeStatus()), nil, authz.EntityUsers, authz.Update)))
		protected.PUT("/:id/verification", ginadapter.Middleware(userC.authorizationService.PoliciesGuard(
			ginadapter.Handler(userC.SetVerification()), nil, authz.EntityUsers, authz.Update)))
		protected.PUT("/:id/roles", ginadapter.Middleware(userC.authorizationService.PoliciesGuard(
			ginadapter.Handler(userC.AssignRoles()), nil, authz.EntityUsersPrivileges, authz.Update)))
		protected.PUT("/:id/admin", ginadapter.Middleware(userC.authorizationService.PoliciesGuard(
			ginadapter.Handler(userC.SetAdminFlag()), nil, authz.EntityUsersPrivileges, authz.Update)))
	}
}

// GetAll godoc
// @Summary List users
// @Description Retrieves users ordered by createdAt and id descending
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param limit query int false "Page size (1-100)" default(10) maximum(100)
// @Param cursor query string false "Opaque cursor returned by the previous page"
// @Success 200 {object} dto.ResponseDto{data=userout.UsersPageResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Router /v1/users [get]
func (userC *UserController) GetAll() func(c *gin.Context) {
	return func(c *gin.Context) {
		request, ok := handlePagination(c)
		if !ok {
			return
		}
		page, err := userC.userService.FindAll(c.Request.Context(), request)
		if err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}

		list := make([]userout.UserResponse, 0, len(page.Items))
		for _, user := range page.Items {
			response, err := userC.userResponse(c, user)
			if err != nil {
				httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
				return
			}
			list = append(list, response)
		}

		nextCursor := ""
		if page.HasNext && len(page.Items) > 0 {
			last := page.Items[len(page.Items)-1]
			nextCursor, err = httpapi.EncodeCursor(authBaseDomain.CursorKey{
				CreatedAt: last.CreatedAt,
				ID:        last.GetId(),
			})
			if err != nil {
				httpapi.WriteProblem(c, httpapi.MapError(
					fmt.Errorf("encode users cursor: %v", err),
					httpapi.RequestID(c),
				))
				return
			}
		}
		c.JSON(http.StatusOK, dto.ResponseDto{
			Status:  http.StatusOK,
			Message: "Ok",
			Data: userout.UsersPageResponse{
				Limit:      request.Limit,
				HasNext:    page.HasNext,
				NextCursor: nextCursor,
				Data:       list,
			},
		})
	}
}

// Create godoc
// @Summary Create user
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body users.CreateUserRequest true "User"
// @Success 201 {object} dto.ResponseDto
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/users [post]
func (userC *UserController) Create() func(c *gin.Context) {
	return func(c *gin.Context) {
		var req users.CreateUserRequest
		if !handleBind(userC.t, c, &req) {
			return
		}
		user := domain.WithPlainPassword(domain.User{
			UserGeneric: authBaseDomain.NewUserGeneric(
				"",
				req.Name,
				req.Email,
				nil,
				false,
				true,
			),
		}, req.Password)
		profile := domain.Profile{
			AccountType:      domain.AccountType(req.AccountType),
			ProfessionalName: req.ProfessionalName,
			Clinic:           req.Clinic,
		}
		if err := userC.userService.CreateWithProfile(c.Request.Context(), user, profile); err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusCreated, dto.ResponseDto{
			Status:  http.StatusCreated,
			Message: "Ok",
			Data:    nil,
		})
	}
}

// GetById godoc
// @Summary Get user by ID
// @Tags Users
// @Security BearerAuth
// @Produce json
// @Param id path string true "User ID"
// @Success 200 {object} dto.ResponseDto{data=userout.UserResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/users/{id} [get]
func (userC *UserController) GetById() func(c *gin.Context) {
	return func(c *gin.Context) {
		id := c.Param("id")
		user, err := userC.userService.FindById(c.Request.Context(), id)
		if err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		response, err := userC.userResponse(c, user)
		if err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{
			Status:  http.StatusOK,
			Message: "Ok",
			Data:    response,
		})
	}
}

// FindFullById godoc
// @Summary Get current user profile
// @Tags Users
// @Security BearerAuth
// @Produce json
// @Success 200 {object} dto.ResponseDto{data=userout.UserResponse}
// @Failure 401 {object} httpapi.Problem
// @Router /v1/users/me [get]
// @Router /v1/users/full-info [get]
func (userC *UserController) FindFullById() func(c *gin.Context) {
	return func(c *gin.Context) {
		userToken, ok := requireIdentity(userC.authorizationService, c)
		if !ok {
			return
		}
		user, err := userC.userService.FindFullById(c.Request.Context(), userToken.GetId())
		if err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		response, err := userC.userResponse(c, user)
		if err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{
			Status:  http.StatusOK,
			Message: "Ok",
			Data:    response,
		})
	}
}

// UpdateOwnProfile godoc
// @Summary Update own profile
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body users.UpdateOwnProfileRequest true "Profile"
// @Success 200 {object} dto.ResponseDto
// @Failure 401 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/users/me [put]
func (userC *UserController) UpdateOwnProfile() func(c *gin.Context) {
	return func(c *gin.Context) {
		userToken, ok := requireIdentity(userC.authorizationService, c)
		if !ok {
			return
		}
		var req users.UpdateOwnProfileRequest
		if !handleBind(userC.t, c, &req) {
			return
		}
		if err := userC.userService.UpdateOwnProfile(c.Request.Context(), userToken.GetId(), userToken.GetId(), req.Name); err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: nil})
	}
}

// ChangePassword godoc
// @Summary Change own password
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body users.ChangePasswordRequest true "Passwords"
// @Success 200 {object} dto.ResponseDto
// @Failure 401 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/users/me/password [put]
func (userC *UserController) ChangePassword() func(c *gin.Context) {
	return func(c *gin.Context) {
		userToken, ok := requireIdentity(userC.authorizationService, c)
		if !ok {
			return
		}
		var req users.ChangePasswordRequest
		if !handleBind(userC.t, c, &req) {
			return
		}
		if err := userC.userService.ChangePassword(c.Request.Context(), userToken.GetId(), req.CurrentPassword, req.NewPassword); err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: nil})
	}
}

// AdminUpdate godoc
// @Summary Admin update user
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "User ID"
// @Param body body users.AdminUpdateUserRequest true "User"
// @Success 200 {object} dto.ResponseDto
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/users/{id} [put]
func (userC *UserController) AdminUpdate() func(c *gin.Context) {
	return func(c *gin.Context) {
		var req users.AdminUpdateUserRequest
		id := c.Param("id")
		if !handleBind(userC.t, c, &req) {
			return
		}
		if err := userC.userService.AdminUpdateUser(c.Request.Context(), id, req.Name, req.Email); err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: nil})
	}
}

// AssignRoles godoc
// @Summary Assign roles to user
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "User ID"
// @Param body body users.AssignUserRolesRequest true "Roles"
// @Success 200 {object} dto.ResponseDto
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Router /v1/users/{id}/roles [put]
func (userC *UserController) AssignRoles() func(c *gin.Context) {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(userC.authorizationService, c)
		if !ok {
			return
		}
		var req users.AssignUserRolesRequest
		if !handleBind(userC.t, c, &req) {
			return
		}
		if err := userC.userService.AssignRoles(c.Request.Context(), actor.GetId(), c.Param("id"), req.RoleIDs); err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: nil})
	}
}

// SetVerification godoc
// @Summary Verify or unverify a vet account
// @Description Only vet accounts can be verified; other account types answer 422
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "User ID"
// @Param body body users.SetVerificationRequest true "Verification"
// @Success 200 {object} dto.ResponseDto
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/users/{id}/verification [put]
func (userC *UserController) SetVerification() func(c *gin.Context) {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(userC.authorizationService, c)
		if !ok {
			return
		}
		var req users.SetVerificationRequest
		if !handleBind(userC.t, c, &req) {
			return
		}
		if err := userC.userService.SetVerification(c.Request.Context(), actor.GetId(), c.Param("id"), *req.Verified); err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: nil})
	}
}

// SetAdminFlag godoc
// @Summary Set admin flag
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "User ID"
// @Param body body users.SetAdminFlagRequest true "Flag"
// @Success 200 {object} dto.ResponseDto
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/users/{id}/admin [put]
func (userC *UserController) SetAdminFlag() func(c *gin.Context) {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(userC.authorizationService, c)
		if !ok {
			return
		}
		var req users.SetAdminFlagRequest
		if !handleBind(userC.t, c, &req) {
			return
		}
		if err := userC.userService.SetAdminFlag(c.Request.Context(), actor.GetId(), c.Param("id"), *req.IsAdmin); err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: nil})
	}
}

// ChangeStatus godoc
// @Summary Change user active status
// @Tags Users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "User ID"
// @Param body body users.SetActiveRequest true "Active flag"
// @Success 200 {object} dto.ResponseDto
// @Failure 401 {object} httpapi.Problem
// @Failure 403 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/users/{id}/change-status [put]
func (userC *UserController) ChangeStatus() func(c *gin.Context) {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(userC.authorizationService, c)
		if !ok {
			return
		}
		var req users.SetActiveRequest
		if !handleBind(userC.t, c, &req) {
			return
		}
		if err := userC.userService.SetActive(c.Request.Context(), actor.GetId(), c.Param("id"), *req.Active); err != nil {
			httpapi.WriteProblem(c, httpapi.MapError(err, httpapi.RequestID(c)))
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: nil})
	}
}

// userResponse maps a user together with its account profile.
func (userC *UserController) userResponse(c *gin.Context, user domain.User) (userout.UserResponse, error) {
	profile, err := userC.userService.ProfileOf(c.Request.Context(), user.GetId())
	if err != nil {
		return userout.UserResponse{}, err
	}
	response := userout.MapDomainToUserResponse(user)
	response.WithProfile(profile)
	return response, nil
}

func requireIdentity(authz authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context], c *gin.Context) (domain.User, bool) {
	userToken, ok := authz.GetUserToken(ginadapter.Wrap(c))
	if !ok {
		httpapi.WriteProblem(c, httpapi.Unauthorized("Authentication required", httpapi.RequestID(c)))
		return domain.User{}, false
	}
	return userToken, true
}
