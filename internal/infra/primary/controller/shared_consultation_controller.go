package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	sharedin "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/shared"
	sharedout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/shared"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// registerConsultationRoutes adds the vet's consultation routes under
// /v1/shared/pets. The use case answers 404 to walkers, owners, suspended
// vets, pets without an active vet access and, for writes, consultations the
// vet did not sign.
func (sc *SharedController) registerConsultationRoutes(shared *gin.RouterGroup) {
	base := "/:id/consultations"
	one := base + "/:cid"
	shared.GET(base, sc.ListConsultations())
	shared.POST(base, sc.CreateConsultation())
	shared.GET(one, sc.GetConsultation())
	shared.PUT(one, sc.UpdateConsultation())
	shared.DELETE(one, sc.DeleteConsultation())
	shared.POST(one+"/attachments", sc.PutConsultationAttachment())
	shared.GET(one+"/attachments/:aid", sc.GetConsultationAttachment())
	shared.DELETE(one+"/attachments/:aid", sc.DeleteConsultationAttachment())
}

// ListConsultations godoc
// @Summary List the consultations of a patient
// @Description Vets with an active, verified access only (404 otherwise). Every consultation, the owner's included, newest first, with its attachments; signedByMe marks the ones the caller signed, the only ones it may change.
// @Tags Shared
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=[]sharedout.ConsultationResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/consultations [get]
func (sc *SharedController) ListConsultations() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		views, err := sc.consultations.ListAsVet(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		out := make([]sharedout.ConsultationResponse, 0, len(views))
		for _, v := range views {
			out = append(out, sharedout.NewConsultationResponse(v))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: out})
	}
}

// GetConsultation godoc
// @Summary Get a consultation of a patient
// @Description Vets with an active, verified access only (404 otherwise).
// @Tags Shared
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Success 200 {object} dto.ResponseDto{data=sharedout.ConsultationResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/consultations/{cid} [get]
func (sc *SharedController) GetConsultation() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		view, err := sc.consultations.GetAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"))
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: sharedout.NewConsultationResponse(view)})
	}
}

// CreateConsultation godoc
// @Summary Record a signed consultation on a patient
// @Description Vets with an active, verified access only (404 otherwise). The doctor, place and signature come from the vet's profile; the body cannot carry them. The owner cannot change it while the vet keeps its access. The pet's limit of 500 consultations counts it (409).
// @Tags Shared
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param body body sharedin.ConsultationRequest true "Consultation"
// @Success 201 {object} dto.ResponseDto{data=sharedout.ConsultationResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/consultations [post]
func (sc *SharedController) CreateConsultation() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindVetConsultationRequest(c)
		if !ok {
			return
		}
		view, err := sc.consultations.CreateAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), in)
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Header("Location", "/v1/shared/pets/"+c.Param("id")+"/consultations/"+view.ID)
		c.JSON(http.StatusCreated, dto.ResponseDto{Status: http.StatusCreated, Message: "Created", Data: sharedout.NewConsultationResponse(view)})
	}
}

// UpdateConsultation godoc
// @Summary Update a consultation I signed
// @Description Only the vet that signed it, while it keeps an active access and its verification (404 otherwise). The version from the last read is required; a stale version returns 409. The doctor, place and signature stay as stored when it was signed.
// @Tags Shared
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Param body body sharedin.ConsultationRequest true "Consultation with version"
// @Success 200 {object} dto.ResponseDto{data=sharedout.ConsultationResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/consultations/{cid} [put]
func (sc *SharedController) UpdateConsultation() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindVetConsultationRequest(c)
		if !ok {
			return
		}
		view, err := sc.consultations.UpdateAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"), in)
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: sharedout.NewConsultationResponse(view)})
	}
}

// DeleteConsultation godoc
// @Summary Delete a consultation I signed
// @Description Only the vet that signed it, while it keeps an active access and its verification (404 otherwise). Its attachments go with it.
// @Tags Shared
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/consultations/{cid} [delete]
func (sc *SharedController) DeleteConsultation() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		if err := sc.consultations.DeleteAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid")); err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// PutConsultationAttachment godoc
// @Summary Attach a file to a consultation I signed
// @Description Same rules as the owner's route: multipart/form-data with one part named file, a JPEG or PNG up to 1 MiB (re-encoded without metadata) or a PDF up to 5 MiB, type detected from the bytes, at most 10 per consultation. Only on consultations the caller signed (404 otherwise).
// @Tags Shared
// @Security BearerAuth
// @Accept multipart/form-data
// @Produce json
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Param file formData file true "JPEG, PNG or PDF"
// @Success 201 {object} dto.ResponseDto{data=sharedout.ConsultationAttachmentResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 413 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/consultations/{cid}/attachments [post]
func (sc *SharedController) PutConsultationAttachment() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		file, ok := readAttachmentUpload(c)
		if !ok {
			return
		}
		a, err := sc.consultations.PutAttachmentAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"),
			file.data, file.filename, file.contentType)
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Header("Location", "/v1/shared/pets/"+c.Param("id")+"/consultations/"+c.Param("cid")+"/attachments/"+a.ID)
		c.JSON(http.StatusCreated, dto.ResponseDto{Status: http.StatusCreated, Message: "Created", Data: sharedout.NewConsultationAttachmentResponse(a)})
	}
}

// GetConsultationAttachment godoc
// @Summary Download a file of a patient's consultation
// @Description Any consultation of a pet the vet has an active, verified access to. Sent as an attachment with X-Content-Type-Options nosniff and Cache-Control private, no-store.
// @Tags Shared
// @Security BearerAuth
// @Produce application/pdf
// @Produce image/jpeg
// @Produce image/png
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Param aid path string true "Attachment ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/consultations/{cid}/attachments/{aid} [get]
func (sc *SharedController) GetConsultationAttachment() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		a, err := sc.consultations.GetAttachmentAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"), c.Param("aid"))
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		writeConsultationAttachment(c, a)
	}
}

// DeleteConsultationAttachment godoc
// @Summary Remove a file of a consultation I signed
// @Description Only on consultations the caller signed (404 otherwise).
// @Tags Shared
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Param aid path string true "Attachment ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/consultations/{cid}/attachments/{aid} [delete]
func (sc *SharedController) DeleteConsultationAttachment() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		if err := sc.consultations.DeleteAttachmentAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"), c.Param("aid")); err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// PageHistory godoc
// @Summary Read the medical history of a patient
// @Description Vets with an active, verified access only (404 otherwise). The owner's timeline: consultations (the owner's included) and vaccine and deworming doses with the fields the vet sees in those sections, newest first. Pass nextCursor back as cursor for the next page.
// @Tags Shared
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Param limit query int false "Page size, 1 to 50" default(20) minimum(1) maximum(50)
// @Param cursor query string false "nextCursor of the previous page"
// @Success 200 {object} dto.ResponseDto{data=sharedout.HistoryPageResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/history [get]
func (sc *SharedController) PageHistory() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		limit, ok := historyLimit(c)
		if !ok {
			return
		}
		entries, next, err := sc.history.PageAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Query("cursor"), limit)
		if err != nil {
			writeHistoryError(c, err)
			return
		}
		out := make([]sharedout.HistoryEntryResponse, 0, len(entries))
		for _, e := range entries {
			out = append(out, sharedout.NewHistoryEntryResponse(e))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: sharedout.HistoryPageResponse{
			Limit: limit, HasNext: next != "", NextCursor: next, Data: out,
		}})
	}
}

func bindVetConsultationRequest(c *gin.Context) (domain.ConsultationInput, bool) {
	var req sharedin.ConsultationRequest
	if !httpapi.BindAndWrite(c, &req) {
		return domain.ConsultationInput{}, false
	}
	return domain.ConsultationInput{
		Kind:         domain.ConsultationKind(req.Kind),
		OccurredOn:   req.OccurredOn,
		OccurredTime: req.OccurredTime,
		WeightKg:     req.WeightKg,
		TemperatureC: req.TemperatureC,
		Observations: req.Observations,
		Diagnosis:    req.Diagnosis,
		MedicalOrder: req.MedicalOrder,
		Version:      req.Version,
	}, true
}
