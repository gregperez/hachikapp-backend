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

// registerVaccineRoutes adds the vet's vaccine routes under /v1/shared/pets.
// The use case answers 404 to walkers, owners, suspended vets, pets without
// an active vet access and, for writes, doses the vet did not sign.
func (sc *SharedController) registerVaccineRoutes(shared *gin.RouterGroup) {
	shared.GET("/:id/vaccines", sc.ListVaccines())
	shared.POST("/:id/vaccines", sc.CreateVaccine())
	shared.PUT("/:id/vaccines/:vid", sc.UpdateVaccine())
	shared.DELETE("/:id/vaccines/:vid", sc.DeleteVaccine())
	shared.PUT("/:id/vaccines/:vid/photo", sc.putVaccineFile(domain.VaccineFilePhoto))
	shared.GET("/:id/vaccines/:vid/photo", sc.getVaccineFile(domain.VaccineFilePhoto))
	shared.DELETE("/:id/vaccines/:vid/photo", sc.deleteVaccineFile(domain.VaccineFilePhoto))
	shared.PUT("/:id/vaccines/:vid/certificate", sc.putVaccineFile(domain.VaccineFileCertificate))
	shared.GET("/:id/vaccines/:vid/certificate", sc.getVaccineFile(domain.VaccineFileCertificate))
	shared.DELETE("/:id/vaccines/:vid/certificate", sc.deleteVaccineFile(domain.VaccineFileCertificate))
}

// ListVaccines godoc
// @Summary List the vaccine doses of a patient
// @Description Vets with an active access only (404 otherwise). Every dose, most recent first; signedByMe marks the doses the caller signed, the only ones it may change.
// @Tags Shared
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=[]sharedout.VaccineResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/vaccines [get]
func (sc *SharedController) ListVaccines() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		views, err := sc.vaccines.ListAsVet(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeVaccineError(c, err)
			return
		}
		out := make([]sharedout.VaccineResponse, 0, len(views))
		for _, v := range views {
			out = append(out, sharedout.NewVaccineResponse(v))
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: out})
	}
}

// CreateVaccine godoc
// @Summary Record a signed vaccine dose on a patient
// @Description Vets with an active access only (404 otherwise). The vet name, place and signature come from the vet's profile; the body cannot carry them. The dose joins the pet's series and its reminders go to the owner, who cannot change or delete it.
// @Tags Shared
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param body body sharedin.VaccineRequest true "Vaccine dose"
// @Success 201 {object} dto.ResponseDto{data=sharedout.VaccineResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/vaccines [post]
func (sc *SharedController) CreateVaccine() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindVetVaccineRequest(c)
		if !ok {
			return
		}
		view, err := sc.vaccines.CreateAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), in)
		if err != nil {
			writeVaccineError(c, err)
			return
		}
		c.Header("Location", "/v1/shared/pets/"+view.PetID+"/vaccines/"+view.ID)
		c.JSON(http.StatusCreated, dto.ResponseDto{Status: http.StatusCreated, Message: "Created", Data: sharedout.NewVaccineResponse(view)})
	}
}

// UpdateVaccine godoc
// @Summary Update a dose I signed
// @Description Only the vet that signed the dose, while it keeps an active access and its verification (404 otherwise). The version from the last read is required; a stale version returns 409. The signature, vet name and place stay as stored when the dose was signed.
// @Tags Shared
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Param body body sharedin.VaccineRequest true "Vaccine dose with version"
// @Success 200 {object} dto.ResponseDto{data=sharedout.VaccineResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/vaccines/{vid} [put]
func (sc *SharedController) UpdateVaccine() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindVetVaccineRequest(c)
		if !ok {
			return
		}
		view, err := sc.vaccines.UpdateAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("vid"), in)
		if err != nil {
			writeVaccineError(c, err)
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: sharedout.NewVaccineResponse(view)})
	}
}

// DeleteVaccine godoc
// @Summary Delete a dose I signed
// @Description Only the vet that signed the dose, while it keeps an active access and its verification (404 otherwise). The series' reminders are recomputed as for an owner's delete.
// @Tags Shared
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/vaccines/{vid} [delete]
func (sc *SharedController) DeleteVaccine() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		if err := sc.vaccines.DeleteAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("vid")); err != nil {
			writeVaccineError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// PutVaccinePhoto godoc
// @Summary Upload or replace the photo of a dose I signed
// @Description Same rules as the owner's route: raw JPEG or PNG up to 1 MiB, re-encoded without metadata, name URL-encoded in X-Filename. Only on doses the caller signed (404 otherwise).
// @Tags Shared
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
// @Router /v1/shared/pets/{id}/vaccines/{vid}/photo [put]
func (sc *SharedController) PutVaccinePhoto() gin.HandlerFunc {
	return sc.putVaccineFile(domain.VaccineFilePhoto)
}

// GetVaccinePhoto godoc
// @Summary Download the photo of a patient's dose
// @Description Any dose of a pet the vet has an active access to.
// @Tags Shared
// @Security BearerAuth
// @Produce image/jpeg
// @Produce image/png
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/vaccines/{vid}/photo [get]
func (sc *SharedController) GetVaccinePhoto() gin.HandlerFunc {
	return sc.getVaccineFile(domain.VaccineFilePhoto)
}

// DeleteVaccinePhoto godoc
// @Summary Remove the photo of a dose I signed
// @Tags Shared
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/vaccines/{vid}/photo [delete]
func (sc *SharedController) DeleteVaccinePhoto() gin.HandlerFunc {
	return sc.deleteVaccineFile(domain.VaccineFilePhoto)
}

// PutVaccineCertificate godoc
// @Summary Upload or replace the certificate of a dose I signed
// @Description Same rules as the owner's route: raw PDF, JPEG or PNG up to 5 MiB, type detected from the bytes, name URL-encoded in X-Filename. Only on doses the caller signed (404 otherwise).
// @Tags Shared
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
// @Router /v1/shared/pets/{id}/vaccines/{vid}/certificate [put]
func (sc *SharedController) PutVaccineCertificate() gin.HandlerFunc {
	return sc.putVaccineFile(domain.VaccineFileCertificate)
}

// GetVaccineCertificate godoc
// @Summary Download the certificate of a patient's dose
// @Description Any dose of a pet the vet has an active access to. Sent as an attachment with X-Content-Type-Options nosniff and Cache-Control private, no-store.
// @Tags Shared
// @Security BearerAuth
// @Produce application/pdf
// @Produce image/jpeg
// @Produce image/png
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/vaccines/{vid}/certificate [get]
func (sc *SharedController) GetVaccineCertificate() gin.HandlerFunc {
	return sc.getVaccineFile(domain.VaccineFileCertificate)
}

// DeleteVaccineCertificate godoc
// @Summary Remove the certificate of a dose I signed
// @Tags Shared
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param vid path string true "Vaccine ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/vaccines/{vid}/certificate [delete]
func (sc *SharedController) DeleteVaccineCertificate() gin.HandlerFunc {
	return sc.deleteVaccineFile(domain.VaccineFileCertificate)
}

func (sc *SharedController) putVaccineFile(kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		data, filename, ok := readVaccineUpload(c, kind)
		if !ok {
			return
		}
		var err error
		if kind == domain.VaccineFileCertificate {
			err = sc.vaccines.PutCertificateAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("vid"), data, filename)
		} else {
			err = sc.vaccines.PutPhotoAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("vid"), data, filename)
		}
		if err != nil {
			writeVaccineError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func (sc *SharedController) getVaccineFile(kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		file, err := sc.vaccines.GetFileAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("vid"), kind)
		if err != nil {
			writeVaccineError(c, err)
			return
		}
		writeVaccineFile(c, file)
	}
}

func (sc *SharedController) deleteVaccineFile(kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		if err := sc.vaccines.DeleteFileAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), c.Param("vid"), kind); err != nil {
			writeVaccineError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func bindVetVaccineRequest(c *gin.Context) (domain.VaccineInput, bool) {
	var req sharedin.VaccineRequest
	if !httpapi.BindAndWrite(c, &req) {
		return domain.VaccineInput{}, false
	}
	return domain.VaccineInput{
		Name:        req.Name,
		AppliedOn:   req.AppliedOn,
		PeriodKind:  domain.VaccinePeriodKind(req.PeriodKind),
		PeriodValue: req.PeriodValue,
		NextDueOn:   req.NextDueOn,
		Version:     req.Version,
	}, true
}
