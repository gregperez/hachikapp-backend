package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gregperez/hachikapp-backend/internal/core"
	"github.com/gregperez/hachikapp-backend/internal/core/domain"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto"
	sharedin "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/inputs/shared"
	sharedout "github.com/gregperez/hachikapp-backend/internal/infra/primary/controller/dto/outputs/shared"
	"github.com/gregperez/hachikapp-backend/internal/infra/primary/httpapi"
)

// registerDoseRoutes adds the vet's routes of one dose kind under
// /v1/shared/pets over uc, the use case of that kind. The use case answers
// 404 to walkers, owners, suspended vets, pets without an active vet access
// and, for writes, doses the vet did not sign.
func (sc *SharedController) registerDoseRoutes(shared *gin.RouterGroup, uc core.VetVaccineUseCase, rt doseRoutes) {
	base := "/:id/" + rt.segment
	dose := base + "/:" + rt.idParam
	shared.GET(base, sc.listDoses(uc, rt))
	shared.POST(base, sc.createDose(uc, rt))
	shared.PUT(dose, sc.updateDose(uc, rt))
	shared.DELETE(dose, sc.deleteDose(uc, rt))
	shared.PUT(dose+"/photo", sc.putDoseFile(uc, rt, domain.VaccineFilePhoto))
	shared.GET(dose+"/photo", sc.getDoseFile(uc, rt, domain.VaccineFilePhoto))
	shared.DELETE(dose+"/photo", sc.deleteDoseFile(uc, rt, domain.VaccineFilePhoto))
	if rt.certificate {
		shared.PUT(dose+"/certificate", sc.putDoseFile(uc, rt, domain.VaccineFileCertificate))
		shared.GET(dose+"/certificate", sc.getDoseFile(uc, rt, domain.VaccineFileCertificate))
		shared.DELETE(dose+"/certificate", sc.deleteDoseFile(uc, rt, domain.VaccineFileCertificate))
	}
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
	return sc.listDoses(sc.vaccines, vaccineRoutes)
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
	return sc.createDose(sc.vaccines, vaccineRoutes)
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
	return sc.updateDose(sc.vaccines, vaccineRoutes)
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
	return sc.deleteDose(sc.vaccines, vaccineRoutes)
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
	return sc.putDoseFile(sc.vaccines, vaccineRoutes, domain.VaccineFilePhoto)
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
	return sc.getDoseFile(sc.vaccines, vaccineRoutes, domain.VaccineFilePhoto)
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
	return sc.deleteDoseFile(sc.vaccines, vaccineRoutes, domain.VaccineFilePhoto)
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
	return sc.putDoseFile(sc.vaccines, vaccineRoutes, domain.VaccineFileCertificate)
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
	return sc.getDoseFile(sc.vaccines, vaccineRoutes, domain.VaccineFileCertificate)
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
	return sc.deleteDoseFile(sc.vaccines, vaccineRoutes, domain.VaccineFileCertificate)
}

func (sc *SharedController) listDoses(uc core.VetVaccineUseCase, rt doseRoutes) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		views, err := uc.ListAsVet(c.Request.Context(), actor.GetId(), c.Param("id"))
		if err != nil {
			writeDoseError(c, rt, err)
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

func (sc *SharedController) createDose(uc core.VetVaccineUseCase, rt doseRoutes) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindVetVaccineRequest(c)
		if !ok {
			return
		}
		view, err := uc.CreateAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), in)
		if err != nil {
			writeDoseError(c, rt, err)
			return
		}
		c.Header("Location", "/v1/shared/pets/"+view.PetID+"/"+rt.segment+"/"+view.ID)
		c.JSON(http.StatusCreated, dto.ResponseDto{Status: http.StatusCreated, Message: "Created", Data: sharedout.NewVaccineResponse(view)})
	}
}

func (sc *SharedController) updateDose(uc core.VetVaccineUseCase, rt doseRoutes) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		in, ok := bindVetVaccineRequest(c)
		if !ok {
			return
		}
		view, err := uc.UpdateAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), rt.doseID(c), in)
		if err != nil {
			writeDoseError(c, rt, err)
			return
		}
		c.JSON(http.StatusOK, dto.ResponseDto{Status: http.StatusOK, Message: "Ok", Data: sharedout.NewVaccineResponse(view)})
	}
}

func (sc *SharedController) deleteDose(uc core.VetVaccineUseCase, rt doseRoutes) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		if err := uc.DeleteAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), rt.doseID(c)); err != nil {
			writeDoseError(c, rt, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func (sc *SharedController) putDoseFile(uc core.VetVaccineUseCase, rt doseRoutes, kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		data, filename, ok := readVaccineUpload(c, rt, kind)
		if !ok {
			return
		}
		var err error
		if kind == domain.VaccineFileCertificate {
			err = uc.PutCertificateAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), rt.doseID(c), data, filename)
		} else {
			err = uc.PutPhotoAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), rt.doseID(c), data, filename)
		}
		if err != nil {
			writeDoseError(c, rt, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func (sc *SharedController) getDoseFile(uc core.VetVaccineUseCase, rt doseRoutes, kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		file, err := uc.GetFileAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), rt.doseID(c), kind)
		if err != nil {
			writeDoseError(c, rt, err)
			return
		}
		writeVaccineFile(c, file)
	}
}

func (sc *SharedController) deleteDoseFile(uc core.VetVaccineUseCase, rt doseRoutes, kind domain.VaccineFileKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := requireIdentity(sc.authorization, c)
		if !ok {
			return
		}
		if err := uc.DeleteFileAsVet(c.Request.Context(), actor.GetId(), c.Param("id"), rt.doseID(c), kind); err != nil {
			writeDoseError(c, rt, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
}

// The vet's deworming routes are the handlers above over the use case given
// to WithDewormings. The methods below document them for swag; each returns
// the handler its route uses.

// ListDewormings godoc
// @Summary List the dewormings of a patient
// @Description Vets with an active access only (404 otherwise). Every deworming, most recent first; signedByMe marks the ones the caller signed, the only ones it may change.
// @Tags Shared
// @Security BearerAuth
// @Produce json
// @Param id path string true "Pet ID"
// @Success 200 {object} dto.ResponseDto{data=[]sharedout.VaccineResponse}
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/dewormings [get]
func (sc *SharedController) ListDewormings() gin.HandlerFunc {
	return sc.listDoses(sc.dewormings, dewormingRoutes)
}

// CreateDeworming godoc
// @Summary Record a signed deworming on a patient
// @Description Vets with an active access only (404 otherwise). periodKind is weeks, months or yearly (single is 422). The vet name, place and signature come from the vet's profile; the body cannot carry them. The owner gets the reminders and cannot change or delete it.
// @Tags Shared
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param body body sharedin.VaccineRequest true "Deworming (name is the product)"
// @Success 201 {object} dto.ResponseDto{data=sharedout.VaccineResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/dewormings [post]
func (sc *SharedController) CreateDeworming() gin.HandlerFunc {
	return sc.createDose(sc.dewormings, dewormingRoutes)
}

// UpdateDeworming godoc
// @Summary Update a deworming I signed
// @Description Only the vet that signed it, while it keeps an active access and its verification (404 otherwise). The version from the last read is required; a stale version returns 409.
// @Tags Shared
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Param body body sharedin.VaccineRequest true "Deworming with version"
// @Success 200 {object} dto.ResponseDto{data=sharedout.VaccineResponse}
// @Failure 400 {object} httpapi.Problem
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 409 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/dewormings/{did} [put]
func (sc *SharedController) UpdateDeworming() gin.HandlerFunc {
	return sc.updateDose(sc.dewormings, dewormingRoutes)
}

// DeleteDeworming godoc
// @Summary Delete a deworming I signed
// @Description Only the vet that signed it, while it keeps an active access and its verification (404 otherwise).
// @Tags Shared
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/dewormings/{did} [delete]
func (sc *SharedController) DeleteDeworming() gin.HandlerFunc {
	return sc.deleteDose(sc.dewormings, dewormingRoutes)
}

// PutDewormingPhoto godoc
// @Summary Upload or replace the photo of a deworming I signed
// @Description Same rules as the owner's route: raw JPEG or PNG up to 1 MiB, re-encoded without metadata, name URL-encoded in X-Filename. Only on dewormings the caller signed (404 otherwise).
// @Tags Shared
// @Security BearerAuth
// @Accept image/jpeg
// @Accept image/png
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Param X-Filename header string false "URL-encoded file name"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Failure 413 {object} httpapi.Problem
// @Failure 422 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/dewormings/{did}/photo [put]
func (sc *SharedController) PutDewormingPhoto() gin.HandlerFunc {
	return sc.putDoseFile(sc.dewormings, dewormingRoutes, domain.VaccineFilePhoto)
}

// GetDewormingPhoto godoc
// @Summary Download the photo of a patient's deworming
// @Description Any deworming of a pet the vet has an active access to.
// @Tags Shared
// @Security BearerAuth
// @Produce image/jpeg
// @Produce image/png
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Success 200 {file} binary
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/dewormings/{did}/photo [get]
func (sc *SharedController) GetDewormingPhoto() gin.HandlerFunc {
	return sc.getDoseFile(sc.dewormings, dewormingRoutes, domain.VaccineFilePhoto)
}

// DeleteDewormingPhoto godoc
// @Summary Remove the photo of a deworming I signed
// @Tags Shared
// @Security BearerAuth
// @Param id path string true "Pet ID"
// @Param did path string true "Deworming ID"
// @Success 204
// @Failure 401 {object} httpapi.Problem
// @Failure 404 {object} httpapi.Problem
// @Router /v1/shared/pets/{id}/dewormings/{did}/photo [delete]
func (sc *SharedController) DeleteDewormingPhoto() gin.HandlerFunc {
	return sc.deleteDoseFile(sc.dewormings, dewormingRoutes, domain.VaccineFilePhoto)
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
