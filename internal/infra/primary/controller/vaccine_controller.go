package controller

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	authBaseCore "github.com/WilsonSayago/authBase/v4/core"
	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	vaccin "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/vaccines"
	vaccout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/vaccines"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/ginadapter"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

const vaccineDateLayout = "2006-01-02"

// doseRoutes is what changes with the dose kind on the owner's and the vet's
// routes: the path segment and id parameter, whether the dose has a
// certificate, the calendar file name and the problem details.
type doseRoutes struct {
	segment       string
	idParam       string
	certificate   bool
	calendarFile  string
	invalidFields string
	stale         string
	invalidFile   string
}

var (
	vaccineRoutes = doseRoutes{
		segment: "vaccines", idParam: "vid", certificate: true, calendarFile: "vacuna-",
		invalidFields: "Vaccine contains invalid fields", stale: "The vaccine was updated by someone else",
		invalidFile: "The file must be a PDF, JPEG or PNG",
	}
	// Dewormings have a photo only: no certificate routes.
	dewormingRoutes = doseRoutes{
		segment: "dewormings", idParam: "did", calendarFile: "desparasitante-",
		invalidFields: "Deworming contains invalid fields", stale: "The deworming was updated by someone else",
		invalidFile: "The photo must be a JPEG or PNG",
	}
)

// routesFor returns the routes of a dose kind; an unknown kind gets none (an
// empty segment), so RunController registers nothing for it.
func routesFor(kind domain.DoseKind) doseRoutes {
	switch kind.OrDefault() {
	case domain.DoseVaccine:
		return vaccineRoutes
	case domain.DoseDeworming:
		return dewormingRoutes
	}
	return doseRoutes{}
}

// doseID is the dose id path parameter of the routes.
func (rt doseRoutes) doseID(c *gin.Context) string { return c.Param(rt.idParam) }

// VaccineController exposes the doses of one kind (vaccines or dewormings) of
// the authenticated account's pets. Ownership is enforced by the use case:
// other accounts' pets are 404.
type VaccineController struct {
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context]
	vaccines      core.VaccineUseCase
	routes        doseRoutes
	r             *gin.Engine
}

// NewVaccineController serves the vaccine routes.
func NewVaccineController(
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context],
	vaccines core.VaccineUseCase,
	r *gin.Engine,
) *VaccineController {
	return NewVaccineControllerFor(domain.DoseVaccine, authorization, vaccines, r)
}

// NewVaccineControllerFor serves the routes of the dose kind over uc, which
// must be the use case of that kind: /v1/pets/{id}/vaccines/{vid} with
// certificate, or /v1/pets/{id}/dewormings/{did} with a photo only.
func NewVaccineControllerFor(
	kind domain.DoseKind,
	authorization authBaseCore.AuthorizationUseCase[domain.User, *ginadapter.Context],
	uc core.VaccineUseCase,
	r *gin.Engine,
) *VaccineController {
	return &VaccineController{authorization: authorization, vaccines: uc, routes: routesFor(kind), r: r}
}

func (vc *VaccineController) RunController() {
	if vc.vaccines == nil || vc.routes.segment == "" {
		return
	}
	group := vc.r.Group("/v1/pets/:id/" + vc.routes.segment)
	group.Use(ginadapter.Middleware(vc.authorization.AuthorizeJWT()))
	dose := "/:" + vc.routes.idParam
	{
		group.GET("", vc.List())
		group.POST("", vc.Create())
		group.PUT(dose, vc.Update())
		group.DELETE(dose, vc.Delete())
		group.PUT(dose+"/photo", vc.putFile(domain.VaccineFilePhoto))
		group.GET(dose+"/photo", vc.getFile(domain.VaccineFilePhoto))
		group.DELETE(dose+"/photo", vc.deleteFile(domain.VaccineFilePhoto))
		if vc.routes.certificate {
			group.PUT(dose+"/certificate", vc.putFile(domain.VaccineFileCertificate))
			group.GET(dose+"/certificate", vc.getFile(domain.VaccineFileCertificate))
			group.DELETE(dose+"/certificate", vc.deleteFile(domain.VaccineFileCertificate))
		}
		group.GET(dose+"/calendar.ics", vc.Calendar())
	}
}

// List godoc
// @Summary List the vaccine doses of one of my pets
// @Description Returns every dose (at most 200), most recent first, with its computed status.
// @Tags Vaccines
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=[]vaccout.VaccineResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines [get]
func (vc *VaccineController) List() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(vc.authorization, c)
		if !ok {
			return
		}
		views, err := vc.vaccines.List(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeDoseError(c, vc.routes, err)
			return
		}
		out := make([]vaccout.VaccineResponse, 0, len(views))
		for _, v := range views {
			out = append(out, toVaccineResponse(v))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: out})
	}
}

// Create godoc
// @Summary Record a vaccine dose
// @Description Adds a dose to one of my pets. A nextDueOn sets a manual due date; otherwise it is computed from the period. At most 200 doses per pet.
// @Tags Vaccines
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param body body vaccin.VaccineRequest true "Vaccine dose"
// @Success 201 {object} dto.ResponseDto{data=vaccout.VaccineResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines [post]
func (vc *VaccineController) Create() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(vc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindVaccineRequest(c)
		if !ok {
			return
		}
		view, err := vc.vaccines.Create(c.Request.Context(), actor.GetId(), c.Param("id"), in)
		if err != nil {
			writeDoseError(c, vc.routes, err)
			return
		}
		c.Header("Location", "/v1/pets/"+view.PetID+"/"+vc.routes.segment+"/"+view.ID)
		c.JSON(http.StatusCreated, dto.ResponseDto{Status: http.StatusCreated, Message: "Created", Data: toVaccineResponse(view)})
	}
}

// Update godoc
// @Summary Update a vaccine dose
// @Description Replaces the dose. The version from the last read is required; a stale version returns 409, and so does a dose signed by a vet (code VACCINE_LOCKED).
// @Tags Vaccines
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Param body body vaccin.VaccineRequest true "Vaccine dose with version"
// @Success 200 {object} dto.ResponseDto{data=vaccout.VaccineResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid} [put]
func (vc *VaccineController) Update() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(vc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindVaccineRequest(c)
		if !ok {
			return
		}
		view, err := vc.vaccines.Update(c.Request.Context(), actor.GetId(), c.Param("id"), vc.routes.doseID(c), in)
		if err != nil {
			writeDoseError(c, vc.routes, err)
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: toVaccineResponse(view)})
	}
}

// Delete godoc
// @Summary Delete a vaccine dose
// @Description A dose signed by a vet cannot be deleted by its owner (409, code VACCINE_LOCKED); the same holds for its photo and certificate.
// @Tags Vaccines
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid} [delete]
func (vc *VaccineController) Delete() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(vc.authorization, c)
		if !ok {
			return
		}
		if err := vc.vaccines.Delete(c.Request.Context(), actor.GetId(), c.Param("id"), vc.routes.doseID(c)); err != nil {
			writeDoseError(c, vc.routes, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// PutPhoto godoc
// @Summary Upload or replace the photo of a vaccine dose
// @Description Raw image body (JPEG or PNG) up to 1 MiB; the type is detected from the bytes and the image is re-encoded without metadata. The original name goes URL-encoded in the X-Filename header.
// @Tags Vaccines
// @Security BearerAuth
// @Accept image/jpeg
// @Accept image/png
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Param X-Filename header string false "URL-encoded file name"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 413 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid}/photo [put]
func (vc *VaccineController) PutPhoto() gin.HandlerFunc { return vc.putFile(domain.VaccineFilePhoto) }

// GetPhoto godoc
// @Summary Download the photo of a vaccine dose
// @Tags Vaccines
// @Security BearerAuth
// @Produce image/jpeg
// @Produce image/png
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid}/photo [get]
func (vc *VaccineController) GetPhoto() gin.HandlerFunc { return vc.getFile(domain.VaccineFilePhoto) }

// DeletePhoto godoc
// @Summary Remove the photo of a vaccine dose
// @Tags Vaccines
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid}/photo [delete]
func (vc *VaccineController) DeletePhoto() gin.HandlerFunc {
	return vc.deleteFile(domain.VaccineFilePhoto)
}

// PutCertificate godoc
// @Summary Upload or replace the certificate of a vaccine dose
// @Description Raw file body (PDF, JPEG or PNG) up to 5 MiB; the type is detected from the bytes. This is the only route that may exceed the global 1 MiB body limit. The original name goes URL-encoded in the X-Filename header.
// @Tags Vaccines
// @Security BearerAuth
// @Accept application/pdf
// @Accept image/jpeg
// @Accept image/png
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Param X-Filename header string false "URL-encoded file name"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 413 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid}/certificate [put]
func (vc *VaccineController) PutCertificate() gin.HandlerFunc {
	return vc.putFile(domain.VaccineFileCertificate)
}

// GetCertificate godoc
// @Summary Download the certificate of a vaccine dose
// @Description Sent as an attachment with X-Content-Type-Options nosniff and Cache-Control private, no-store.
// @Tags Vaccines
// @Security BearerAuth
// @Produce application/pdf
// @Produce image/jpeg
// @Produce image/png
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid}/certificate [get]
func (vc *VaccineController) GetCertificate() gin.HandlerFunc {
	return vc.getFile(domain.VaccineFileCertificate)
}

// DeleteCertificate godoc
// @Summary Remove the certificate of a vaccine dose
// @Tags Vaccines
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid}/certificate [delete]
func (vc *VaccineController) DeleteCertificate() gin.HandlerFunc {
	return vc.deleteFile(domain.VaccineFileCertificate)
}

// putFile uploads the photo (1 MiB) or the certificate (5 MiB). The body is the
// raw file; the original name travels URL-encoded in X-Filename. The
// Content-Type header is not trusted: the type is detected from the bytes.
func (vc *VaccineController) putFile(kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(vc.authorization, c)
		if !ok {
			return
		}
		data, filename, ok := readVaccineUpload(c, vc.routes, kind)
		if !ok {
			return
		}
		var err error
		if kind == domain.VaccineFileCertificate {
			err = vc.vaccines.PutCertificate(c.Request.Context(), actor.GetId(), c.Param("id"), vc.routes.doseID(c), data, filename)
		} else {
			err = vc.vaccines.PutPhoto(c.Request.Context(), actor.GetId(), c.Param("id"), vc.routes.doseID(c), data, filename)
		}
		if err != nil {
			writeDoseError(c, vc.routes, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// readVaccineUpload reads the raw body of a dose file upload, up to 1 MiB for
// a photo and 5 MiB for a certificate, and the URL-encoded X-Filename. On
// failure it writes the problem and returns false.
func readVaccineUpload(c *gin.Context, rt doseRoutes, kind domain.VaccineFileKind) (data []byte, filename string, ok bool) {
	limit := int64(domain.MaxPetPhotoBytes)
	if kind == domain.VaccineFileCertificate {
		limit = domain.MaxVaccineCertificateBytes
	}
	if c.Request.Body != nil {
		body := http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		defer body.Close()
		var err error
		if data, err = io.ReadAll(body); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeDoseError(c, rt, domain.ErrVaccineFileTooLarge)
			} else {
				writeDoseError(c, rt, domain.ErrInvalidVaccineFile)
			}
			return nil, "", false
		}
	}
	if raw := c.GetHeader("X-Filename"); raw != "" {
		if decoded, err := url.PathUnescape(raw); err == nil {
			filename = decoded
		}
	}
	return data, filename, true
}

// writeVaccineFile sends a dose file as a non-cached attachment.
func writeVaccineFile(c *gin.Context, file domain.VaccineFile) {
	setDownloadHeaders(c, contentDisposition(file.Filename))
	c.Data(http.StatusOK, file.ContentType, file.Data)
}

func (vc *VaccineController) getFile(kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(vc.authorization, c)
		if !ok {
			return
		}
		file, err := vc.vaccines.GetFile(c.Request.Context(), actor.GetId(), c.Param("id"), vc.routes.doseID(c), kind)
		if err != nil {
			writeDoseError(c, vc.routes, err)
			return
		}
		writeVaccineFile(c, file)
	}
}

func (vc *VaccineController) deleteFile(kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(vc.authorization, c)
		if !ok {
			return
		}
		if err := vc.vaccines.DeleteFile(c.Request.Context(), actor.GetId(), c.Param("id"), vc.routes.doseID(c), kind); err != nil {
			writeDoseError(c, vc.routes, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// Calendar godoc
// @Summary Download the next dose as a calendar event
// @Description All-day iCalendar event on the next due date with reminders 7 days before and on the day at 09:00. 404 when the dose has no next date.
// @Tags Vaccines
// @Security BearerAuth
// @Produce text/calendar
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/vaccines/{vid}/calendar.ics [get]
func (vc *VaccineController) Calendar() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(vc.authorization, c)
		if !ok {
			return
		}
		ics, err := vc.vaccines.Calendar(c.Request.Context(), actor.GetId(), c.Param("id"), vc.routes.doseID(c))
		if err != nil {
			writeDoseError(c, vc.routes, err)
			return
		}
		setDownloadHeaders(c, `attachment; filename="`+vc.routes.calendarFile+slugID(vc.routes.doseID(c))+`.ics"`)
		c.Data(http.StatusOK, "text/calendar; charset=utf-8", ics)
	}
}

// The deworming routes are the handlers above served by
// NewVaccineControllerFor(domain.DoseDeworming, ...) over the deworming use
// case. The methods below document them for swag; each returns the handler
// its route uses.

// ListDewormings godoc
// @Summary List the dewormings of one of my pets
// @Description Returns every deworming (at most 200), most recent first, with its computed status. Never includes vaccines.
// @Tags Dewormings
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=[]vaccout.VaccineResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/dewormings [get]
func (vc *VaccineController) ListDewormings() gin.HandlerFunc { return vc.List() }

// CreateDeworming godoc
// @Summary Record a deworming
// @Description Adds a deworming to one of my pets. periodKind is weeks, months or yearly (single is 422). A nextDueOn sets a manual due date; otherwise it is computed from the period. At most 200 dewormings per pet (409).
// @Tags Dewormings
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param body body vaccin.VaccineRequest true "Deworming (name is the product)"
// @Success 201 {object} dto.ResponseDto{data=vaccout.VaccineResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/dewormings [post]
func (vc *VaccineController) CreateDeworming() gin.HandlerFunc { return vc.Create() }

// UpdateDeworming godoc
// @Summary Update a deworming
// @Description Replaces the deworming. The version from the last read is required; a stale version returns 409, and so does a deworming signed by a vet (code VACCINE_LOCKED).
// @Tags Dewormings
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Param body body vaccin.VaccineRequest true "Deworming with version"
// @Success 200 {object} dto.ResponseDto{data=vaccout.VaccineResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/dewormings/{did} [put]
func (vc *VaccineController) UpdateDeworming() gin.HandlerFunc { return vc.Update() }

// DeleteDeworming godoc
// @Summary Delete a deworming
// @Description A deworming signed by a vet cannot be deleted by its owner (409, code VACCINE_LOCKED); the same holds for its photo.
// @Tags Dewormings
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/dewormings/{did} [delete]
func (vc *VaccineController) DeleteDeworming() gin.HandlerFunc { return vc.Delete() }

// PutDewormingPhoto godoc
// @Summary Upload or replace the photo of a deworming
// @Description Raw image body (JPEG or PNG) up to 1 MiB; the type is detected from the bytes and the image is re-encoded without metadata. The original name goes URL-encoded in the X-Filename header. Dewormings have no certificate.
// @Tags Dewormings
// @Security BearerAuth
// @Accept image/jpeg
// @Accept image/png
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Param X-Filename header string false "URL-encoded file name"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 413 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/pets/{id}/dewormings/{did}/photo [put]
func (vc *VaccineController) PutDewormingPhoto() gin.HandlerFunc {
	return vc.putFile(domain.VaccineFilePhoto)
}

// GetDewormingPhoto godoc
// @Summary Download the photo of a deworming
// @Tags Dewormings
// @Security BearerAuth
// @Produce image/jpeg
// @Produce image/png
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/dewormings/{did}/photo [get]
func (vc *VaccineController) GetDewormingPhoto() gin.HandlerFunc {
	return vc.getFile(domain.VaccineFilePhoto)
}

// DeleteDewormingPhoto godoc
// @Summary Remove the photo of a deworming
// @Tags Dewormings
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Router /v1/pets/{id}/dewormings/{did}/photo [delete]
func (vc *VaccineController) DeleteDewormingPhoto() gin.HandlerFunc {
	return vc.deleteFile(domain.VaccineFilePhoto)
}

// DewormingCalendar godoc
// @Summary Download the next deworming as a calendar event
// @Description All-day iCalendar event "Desparasitar a {pet}: {product}" on the next due date, with reminders 7 days before and on the day at 09:00 and a UID distinct from any vaccine's. 404 when the deworming has no next date.
// @Tags Dewormings
// @Security BearerAuth
// @Produce text/calendar
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/pets/{id}/dewormings/{did}/calendar.ics [get]
func (vc *VaccineController) DewormingCalendar() gin.HandlerFunc { return vc.Calendar() }

func setDownloadHeaders(c *gin.Context, disposition string) {
	c.Header("Content-Disposition", disposition)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "private, no-store")
}

// contentDisposition builds an attachment header whose quoted name is plain
// ASCII without quotes or backslashes, plus the RFC 5987 UTF-8 name.
func contentDisposition(name string) string {
	var ascii strings.Builder
	for _, r := range name {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' {
			ascii.WriteRune(r)
		}
	}
	fallback := strings.TrimSpace(ascii.String())
	if fallback == "" {
		fallback = "archivo"
	}
	return `attachment; filename="` + fallback + `"; filename*=UTF-8''` + rfc5987Escape(name)
}

func slugID(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(id) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "dosis"
	}
	return b.String()
}

func bindVaccineRequest(c *gin.Context) (domain.VaccineInput, bool) {
	var req vaccin.VaccineRequest
	if !httpapi.BindAndWrite(c, &req) {
		return domain.VaccineInput{}, false
	}
	return domain.VaccineInput{
		Name:        req.Name,
		AppliedOn:   req.AppliedOn,
		PeriodKind:  domain.VaccinePeriodKind(req.PeriodKind),
		PeriodValue: req.PeriodValue,
		NextDueOn:   req.NextDueOn,
		VetName:     req.VetName,
		Place:       req.Place,
		Version:     req.Version,
	}, true
}

// writeDoseError maps a dose error to its problem, worded for the routes' kind.
func writeDoseError(c *gin.Context, rt doseRoutes, err error) {
	requestID := httpapi.RequestID(c)
	var invalid *domain.PetValidationError
	var maxErr *http.MaxBytesError
	switch {
	case errors.As(err, &invalid):
		fields := make([]httpapi.FieldError, 0, len(invalid.Issues))
		for _, issue := range invalid.Issues {
			fields = append(fields, httpapi.FieldError{Field: issue.Field, Code: issue.Code})
		}
		httpapi.WriteProblem(c, httpapi.Validation(rt.invalidFields, requestID, fields))
	case errors.Is(err, domain.ErrVaccineFileTooLarge), errors.As(err, &maxErr):
		p := httpapi.PayloadTooLarge(requestID)
		p.Detail = "The file is too large"
		httpapi.WriteProblem(c, p)
	case errors.Is(err, domain.ErrInvalidVaccineFile):
		httpapi.WriteProblem(c, httpapi.Validation(rt.invalidFile, requestID,
			[]httpapi.FieldError{{Field: "file", Code: "format"}}))
	case errors.Is(err, domain.ErrVaccineLimitReached):
		httpapi.WriteProblem(c, httpapi.Conflict("The pet already has 200 vaccine records", requestID))
	case errors.Is(err, domain.ErrDewormingLimitReached):
		httpapi.WriteProblem(c, httpapi.Conflict("The pet already has 200 deworming records", requestID))
	case errors.Is(err, domain.ErrStaleVersion):
		httpapi.WriteProblem(c, httpapi.Conflict(rt.stale, requestID))
	case errors.Is(err, domain.ErrVaccineLocked):
		httpapi.WriteProblem(c, httpapi.VaccineLocked(requestID))
	default:
		httpapi.WriteProblem(c, httpapi.MapError(err, requestID))
	}
}

func toVaccineResponse(v domain.VaccineView) vaccout.VaccineResponse {
	nextDue := ""
	if v.NextDueOn != nil {
		nextDue = v.NextDueOn.UTC().Format(vaccineDateLayout)
	}
	return vaccout.VaccineResponse{
		ID:              v.ID,
		PetID:           v.PetID,
		Name:            v.Name,
		AppliedOn:       v.AppliedOn.UTC().Format(vaccineDateLayout),
		PeriodKind:      string(v.PeriodKind),
		PeriodValue:     v.PeriodValue,
		NextDueOn:       nextDue,
		NextDueManual:   v.NextDueManual,
		VetName:         v.VetName,
		Place:           v.Place,
		HasPhoto:        v.HasPhoto,
		HasCertificate:  v.HasCertificate,
		Locked:          v.Locked,
		RecordedByLabel: v.RecordedByLabel,
		Status:          string(v.Status),
		Version:         v.Version,
		CreatedAt:       v.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:       v.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// rfc5987Escape percent-encodes everything outside the RFC 5987 attr-char set.
func rfc5987Escape(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || strings.IndexByte("!#$&+-.^_`|~", ch) >= 0 {
			b.WriteByte(ch)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[ch>>4])
		b.WriteByte(hex[ch&15])
	}
	return b.String()
}
