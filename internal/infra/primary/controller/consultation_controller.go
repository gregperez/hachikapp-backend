package controller

import (
	"errors"
	"io"
	"mime"
	"net/http"

	authBaseCore "github.com/WilsonSayago/authBase/v4/core"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	consin "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/consultations"
	consout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/consultations"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/ginadapter"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// attachmentFormField is the multipart field of an attachment upload.
const attachmentFormField = "file"

// maxAttachmentBody bounds a whole attachment upload: the largest file (a
// PDF) plus room for the multipart framing. The file itself is checked
// against domain.MaxConsultationPDFBytes while it is read.
const maxAttachmentBody = domain.MaxConsultationPDFBytes + 64<<10

// errMultipartRequired is an attachment upload that is not multipart/form-data
// or holds more than one file.
var errMultipartRequired = errors.New("send one file as multipart/form-data")

// ConsultationController exposes the consultations of the authenticated
// account's pets and their attachments. Ownership is enforced by the use
// case: other accounts' pets, and consultations or attachments of another
// pet or consultation, are 404.
type ConsultationController struct {
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context]
	consultations core.ConsultationUseCase
	r             *gin.Engine
}

func NewConsultationController(
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context],
	consultations core.ConsultationUseCase,
	r *gin.Engine,
) *ConsultationController {
	return &ConsultationController{authorization: authorization, consultations: consultations, r: r}
}

func (cc *ConsultationController) RunController() {
	if cc.consultations == nil {
		return
	}
	group := cc.r.Group("/v1/pets/:id/consultations")
	group.Use(ginadapter.Middleware(cc.authorization.AuthorizeJWT()))
	{
		group.GET("", cc.List())
		group.POST("", cc.Create())
		group.GET("/:cid", cc.Get())
		group.PUT("/:cid", cc.Update())
		group.DELETE("/:cid", cc.Delete())
		group.POST("/:cid/attachments", cc.PutAttachment())
		group.GET("/:cid/attachments/:aid", cc.GetAttachment())
		group.DELETE("/:cid/attachments/:aid", cc.DeleteAttachment())
	}
}

// List godoc
// @Summary List the consultations of one of my pets
// @Description Every consultation (at most 500), newest first (date, then time; untimed ones last in their day), with its attachments. locked marks the ones signed by a vet that keeps its access; deletable the ones I may delete.
// @Tags Consultations
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=[]consout.ConsultationResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/consultations [get]
func (cc *ConsultationController) List() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(cc.authorization, c)
		if !ok {
			return
		}
		views, err := cc.consultations.List(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		out := make([]consout.ConsultationResponse, 0, len(views))
		for _, v := range views {
			out = append(out, toConsultationResponse(v))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: out})
	}
}

// Get godoc
// @Summary Get a consultation of one of my pets
// @Tags Consultations
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Success 200 {object} dto.ResponseDto{data=consout.ConsultationResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/consultations/{cid} [get]
func (cc *ConsultationController) Get() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(cc.authorization, c)
		if !ok {
			return
		}
		view, err := cc.consultations.Get(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"))
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: toConsultationResponse(view)})
	}
}

// Create godoc
// @Summary Record a consultation
// @Description Adds a consultation to one of my pets. Only kind and occurredOn are required (not in the future, Chile time; on today, occurredTime may not be later than now). The weight stays in the history and never changes the pet's. At most 500 consultations per pet (409). Attachments are uploaded afterwards.
// @Tags Consultations
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param body body consin.ConsultationRequest true "Consultation"
// @Success 201 {object} dto.ResponseDto{data=consout.ConsultationResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/consultations [post]
func (cc *ConsultationController) Create() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(cc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindConsultationRequest(c)
		if !ok {
			return
		}
		view, err := cc.consultations.Create(c.Request.Context(), actor.GetId(), c.Param("id"), in)
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Header("Location", "/v1/pets/"+view.PetID+"/consultations/"+view.ID)
		c.JSON(http.StatusCreated, dto.ResponseDto{Status: http.StatusCreated, Message: "Created", Data: toConsultationResponse(view)})
	}
}

// Update godoc
// @Summary Update a consultation
// @Description Replaces a consultation I recorded. The version from the last read is required; a stale version returns 409, and so does a consultation signed by a vet (code CONSULTATION_LOCKED), even after the vet lost its access.
// @Tags Consultations
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Param body body consin.ConsultationRequest true "Consultation with version"
// @Success 200 {object} dto.ResponseDto{data=consout.ConsultationResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/consultations/{cid} [put]
func (cc *ConsultationController) Update() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(cc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindConsultationRequest(c)
		if !ok {
			return
		}
		view, err := cc.consultations.Update(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"), in)
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: toConsultationResponse(view)})
	}
}

// Delete godoc
// @Summary Delete a consultation
// @Description Deletes the consultation with its attachments. One signed by a vet is 409 (code CONSULTATION_LOCKED) while that vet keeps an active, verified access; once it lost it (deletable is true), I may delete it.
// @Tags Consultations
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/consultations/{cid} [delete]
func (cc *ConsultationController) Delete() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(cc.authorization, c)
		if !ok {
			return
		}
		if err := cc.consultations.Delete(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid")); err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// PutAttachment godoc
// @Summary Attach a file to a consultation
// @Description multipart/form-data with one part named file: a JPEG or PNG image up to 1 MiB (re-encoded without metadata) or a PDF up to 5 MiB. The type is detected from the bytes; a declared part type (other than application/octet-stream) must match it. At most 10 files per consultation (409). This route may exceed the global 1 MiB body limit. Signed consultations are 409 (code CONSULTATION_LOCKED).
// @Tags Consultations
// @Security BearerAuth
// @Accept multipart/form-data
// @Produce json
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Param file formData file true "JPEG, PNG or PDF"
// @Success 201 {object} dto.ResponseDto{data=consout.AttachmentResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 413 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/consultations/{cid}/attachments [post]
func (cc *ConsultationController) PutAttachment() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(cc.authorization, c)
		if !ok {
			return
		}
		file, ok := readAttachmentUpload(c)
		if !ok {
			return
		}
		a, err := cc.consultations.PutAttachment(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"),
			file.data, file.filename, file.contentType)
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Header("Location", "/v1/pets/"+c.Param("id")+"/consultations/"+c.Param("cid")+"/attachments/"+a.ID)
		c.JSON(http.StatusCreated, dto.ResponseDto{Status: http.StatusCreated, Message: "Created", Data: consout.NewAttachmentResponse(a)})
	}
}

// GetAttachment godoc
// @Summary Download a file of a consultation
// @Description Sent as an attachment with X-Content-Type-Options nosniff and Cache-Control private, no-store.
// @Tags Consultations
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
// @Router /v1/pets/{id}/consultations/{cid}/attachments/{aid} [get]
func (cc *ConsultationController) GetAttachment() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(cc.authorization, c)
		if !ok {
			return
		}
		a, err := cc.consultations.GetAttachment(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"), c.Param("aid"))
		if err != nil {
			writeConsultationError(c, err)
			return
		}
		writeConsultationAttachment(c, a)
	}
}

// DeleteAttachment godoc
// @Summary Remove a file of a consultation
// @Description Signed consultations are 409 (code CONSULTATION_LOCKED).
// @Tags Consultations
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param cid path string true "Consultation ID"
// @Param aid path string true "Attachment ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/consultations/{cid}/attachments/{aid} [delete]
func (cc *ConsultationController) DeleteAttachment() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(cc.authorization, c)
		if !ok {
			return
		}
		if err := cc.consultations.DeleteAttachment(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("cid"), c.Param("aid")); err != nil {
			writeConsultationError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// uploadedFile is the file part of an attachment upload: its bytes, the
// client's file name and the part's declared Content-Type ("" when absent).
type uploadedFile struct {
	data                  []byte
	filename, contentType string
}

// readAttachmentUpload reads the single "file" part of a multipart upload,
// streaming it (no temporary files) up to domain.MaxConsultationPDFBytes; the
// whole body is capped at maxAttachmentBody. The use case checks the type
// and the per-type size. On failure it writes the problem and returns false.
func readAttachmentUpload(c *gin.Context) (uploadedFile, bool) {
	if c.Request.Body != nil {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxAttachmentBody)
	}
	if mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type")); err != nil || mediaType != "multipart/form-data" {
		writeConsultationError(c, errMultipartRequired)
		return uploadedFile{}, false
	}
	reader, err := c.Request.MultipartReader()
	if err != nil {
		writeConsultationError(c, errMultipartRequired)
		return uploadedFile{}, false
	}
	var (
		file  uploadedFile
		found bool
	)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeConsultationError(c, uploadReadError(err))
			return uploadedFile{}, false
		}
		if part.FormName() != attachmentFormField {
			if _, err := io.Copy(io.Discard, part); err != nil {
				writeConsultationError(c, uploadReadError(err))
				return uploadedFile{}, false
			}
			continue
		}
		if found {
			writeConsultationError(c, errMultipartRequired)
			return uploadedFile{}, false
		}
		data, err := io.ReadAll(io.LimitReader(part, domain.MaxConsultationPDFBytes+1))
		if err != nil {
			writeConsultationError(c, uploadReadError(err))
			return uploadedFile{}, false
		}
		if len(data) > domain.MaxConsultationPDFBytes {
			writeConsultationError(c, domain.ErrConsultationAttachmentTooLarge)
			return uploadedFile{}, false
		}
		file = uploadedFile{data: data, filename: part.FileName(), contentType: part.Header.Get("Content-Type")}
		found = true
	}
	if !found {
		httpapi.WriteProblem(c, httpapi.Validation("The upload has no file", httpapi.RequestID(c),
			[]httpapi.FieldError{{Field: attachmentFormField, Code: "required"}}))
		return uploadedFile{}, false
	}
	return file, true
}

// uploadReadError maps a failure reading the upload: an oversized body is
// 413, anything else a malformed multipart body.
func uploadReadError(err error) error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return domain.ErrConsultationAttachmentTooLarge
	}
	return errMultipartRequired
}

// writeConsultationAttachment sends a consultation file as a non-cached attachment.
func writeConsultationAttachment(c *gin.Context, a domain.ConsultationAttachment) {
	setDownloadHeaders(c, contentDisposition(a.Filename))
	c.Data(http.StatusOK, a.ContentType, a.Data)
}

func bindConsultationRequest(c *gin.Context) (domain.ConsultationInput, bool) {
	var req consin.ConsultationRequest
	if !httpapi.BindAndWrite(c, &req) {
		return domain.ConsultationInput{}, false
	}
	return domain.ConsultationInput{
		Kind:         domain.ConsultationKind(req.Kind),
		OccurredOn:   req.OccurredOn,
		OccurredTime: req.OccurredTime,
		DoctorName:   req.DoctorName,
		Place:        req.Place,
		WeightKg:     req.WeightKg,
		TemperatureC: req.TemperatureC,
		Observations: req.Observations,
		Diagnosis:    req.Diagnosis,
		MedicalOrder: req.MedicalOrder,
		Version:      req.Version,
	}, true
}

func toConsultationResponse(v domain.ConsultationView) consout.ConsultationResponse {
	return consout.NewConsultationResponse(v)
}

// writeConsultationError maps a consultation error to its problem; the
// owner's and the vet's routes share it.
func writeConsultationError(c *gin.Context, err error) {
	requestID := httpapi.RequestID(c)
	var invalid *domain.PetValidationError
	switch {
	case errors.As(err, &invalid):
		httpapi.WriteProblem(c, httpapi.Validation("Consultation contains invalid fields", requestID, fieldErrors(invalid)))
	case errors.Is(err, errMultipartRequired):
		httpapi.WriteProblem(c, httpapi.BadRequest("Send one file as multipart/form-data in the field file", requestID))
	case errors.Is(err, domain.ErrConsultationAttachmentTooLarge):
		p := httpapi.PayloadTooLarge(requestID)
		p.Detail = "The file is too large"
		httpapi.WriteProblem(c, p)
	case errors.Is(err, domain.ErrInvalidConsultationAttachment):
		httpapi.WriteProblem(c, httpapi.Validation("The file must be a JPEG, PNG or PDF", requestID,
			[]httpapi.FieldError{{Field: attachmentFormField, Code: "format"}}))
	case errors.Is(err, domain.ErrConsultationLimitReached):
		httpapi.WriteProblem(c, httpapi.Conflict("The pet already has 500 consultations", requestID))
	case errors.Is(err, domain.ErrAttachmentLimitReached):
		httpapi.WriteProblem(c, httpapi.Conflict("The consultation already has 10 attachments", requestID))
	case errors.Is(err, domain.ErrStaleVersion):
		httpapi.WriteProblem(c, httpapi.Conflict("The consultation was updated by someone else", requestID))
	case errors.Is(err, domain.ErrConsultationLocked):
		httpapi.WriteProblem(c, httpapi.ConsultationLocked(requestID))
	default:
		httpapi.WriteProblem(c, httpapi.MapError(err, requestID))
	}
}
