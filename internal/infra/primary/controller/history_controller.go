package controller

import (
	"errors"
	"net/http"
	"strconv"

	authBaseCore "github.com/WilsonSayago/authBase/v4/core"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	consout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/consultations"
	histout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/history"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/ginadapter"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// HistoryController exposes the medical history timeline of the
// authenticated account's pets (other accounts' pets are 404).
type HistoryController struct {
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context]
	history       core.HistoryUseCase
	r             *gin.Engine
}

func NewHistoryController(
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context],
	history core.HistoryUseCase,
	r *gin.Engine,
) *HistoryController {
	return &HistoryController{authorization: authorization, history: history, r: r}
}

func (hc *HistoryController) RunController() {
	if hc.history == nil {
		return
	}
	group := hc.r.Group("/v1/pets/:id/history")
	group.Use(ginadapter.Middleware(hc.authorization.AuthorizeJWT()))
	group.GET("", hc.Page())
}

// Page godoc
// @Summary Read the medical history of one of my pets
// @Description Consultations, vaccines and dewormings (superseded doses included) in one timeline, newest first: date, then time (untimed entries last in their day), then source and id. Doses are read-only here and have no time. Pass nextCursor back as cursor for the next page; pages never repeat nor skip entries.
// @Tags History
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Param limit query int false "Page size, 1 to 50" default(20) minimum(1) maximum(50)
// @Param cursor query string false "nextCursor of the previous page"
// @Success 200 {object} dto.ResponseDto{data=histout.HistoryPageResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/history [get]
func (hc *HistoryController) Page() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(hc.authorization, c)
		if !ok {
			return
		}
		limit, ok := historyLimit(c)
		if !ok {
			return
		}
		entries, next, err := hc.history.Page(c.Request.Context(), actor.GetId(), c.Param("id"), c.Query("cursor"), limit)
		if err != nil {
			writeHistoryError(c, err)
			return
		}
		out := make([]histout.HistoryEntryResponse, 0, len(entries))
		for _, e := range entries {
			out = append(out, toHistoryEntryResponse(e))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: histout.HistoryPageResponse{
			Limit: limit, HasNext: next != "", NextCursor: next, Data: out,
		}})
	}
}

// historyLimit reads the limit query parameter: absent is
// domain.DefaultHistoryPageLimit; anything but one integer from 1 to
// domain.MaxHistoryPageLimit (an explicit 0 included) is a 422 on "limit".
func historyLimit(c *gin.Context) (int, bool) {
	values, present := c.GetQueryArray("limit")
	if !present {
		return domain.DefaultHistoryPageLimit, true
	}
	code := "invalid"
	if len(values) == 1 {
		if limit, err := strconv.Atoi(values[0]); err == nil {
			if limit >= 1 && limit <= domain.MaxHistoryPageLimit {
				return limit, true
			}
			code = "range"
		}
	}
	writeHistoryError(c, &domain.PetValidationError{Issues: []domain.PetFieldIssue{{Field: "limit", Code: code}}})
	return 0, false
}

// writeHistoryError maps a history error to its problem; the owner's and the
// vet's routes share it.
func writeHistoryError(c *gin.Context, err error) {
	requestID := httpapi.RequestID(c)
	var invalid *domain.PetValidationError
	switch {
	case errors.As(err, &invalid):
		httpapi.WriteProblem(c, httpapi.Validation("History query contains invalid fields", requestID, fieldErrors(invalid)))
	case errors.Is(err, domain.ErrInvalidHistoryCursor):
		httpapi.WriteProblem(c, httpapi.Validation("History query contains invalid fields", requestID,
			[]httpapi.FieldError{{Field: "cursor", Code: "invalid"}}))
	default:
		httpapi.WriteProblem(c, httpapi.MapError(err, requestID))
	}
}

// toHistoryEntryResponse builds the owner's view of a timeline entry, with
// the same dose fields as the owner's vaccine and deworming sections.
func toHistoryEntryResponse(e domain.HistoryEntry) histout.HistoryEntryResponse {
	out := histout.HistoryEntryResponse{
		Source:     string(e.Source),
		ID:         e.ID,
		OccurredOn: e.OccurredOn.UTC().Format(vaccineDateLayout),
	}
	if e.OccurredTime != nil {
		out.OccurredTime = *e.OccurredTime
	}
	if e.Consultation != nil {
		c := consout.NewConsultationResponse(*e.Consultation)
		out.Consultation = &c
	}
	if e.Dose != nil {
		d := toVaccineResponse(*e.Dose)
		out.Dose = &d
	}
	return out
}
