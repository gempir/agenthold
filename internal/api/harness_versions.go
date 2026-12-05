package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/harnessupdate"
)

func apiHarnessVersion(s harnessupdate.State) gen.HarnessVersionState {
	out := gen.HarnessVersionState{
		HarnessId: s.HarnessID, Name: s.Name, Updatable: s.Updatable, ImageVersion: s.ImageVersion,
		Version: s.Version, FromImage: s.FromImage, LatestVersion: s.LatestVersion, AutoUpdate: s.AutoUpdate,
		UpdateAvailable: s.UpdateAvailable(), CheckError: s.CheckError,
	}
	if !s.CheckedAt.IsZero() {
		t := s.CheckedAt.UTC()
		out.CheckedAt = &t
	}
	return out
}

func (a *API) harnessVersions(ctx context.Context) (*harnessupdate.Service, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.HarnessVersions == nil {
		return nil, errStatus(http.StatusServiceUnavailable, "harness version management is not configured")
	}
	return a.HarnessVersions, nil
}

func harnessVersionErr(err error) error {
	switch {
	case errors.Is(err, harnessupdate.ErrUnknown):
		return errStatus(http.StatusNotFound, err.Error())
	case errors.Is(err, harnessupdate.ErrNoRelease):
		return errStatus(http.StatusBadGateway, err.Error())
	}
	return err
}

func (a *API) harnessVersionList(ctx context.Context, svc *harnessupdate.Service) ([]gen.HarnessVersionState, error) {
	list, err := svc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]gen.HarnessVersionState, 0, len(list))
	for _, s := range list {
		out = append(out, apiHarnessVersion(s))
	}
	return out, nil
}

// ListHarnessVersions implements gen.StrictServerInterface.
func (a *API) ListHarnessVersions(ctx context.Context, _ gen.ListHarnessVersionsRequestObject) (gen.ListHarnessVersionsResponseObject, error) {
	svc, err := a.harnessVersions(ctx)
	if err != nil {
		return nil, err
	}
	out, err := a.harnessVersionList(ctx, svc)
	if err != nil {
		return nil, err
	}
	return gen.ListHarnessVersions200JSONResponse(out), nil
}

// CheckHarnessVersions implements gen.StrictServerInterface. Failures of the
// release channels are saved per harness (checkError), not returned.
func (a *API) CheckHarnessVersions(ctx context.Context, req gen.CheckHarnessVersionsRequestObject) (gen.CheckHarnessVersionsResponseObject, error) {
	svc, err := a.harnessVersions(ctx)
	if err != nil {
		return nil, err
	}
	id := ""
	if req.Params.HarnessId != nil {
		id = *req.Params.HarnessId
	}
	if err := svc.Check(ctx, id); errors.Is(err, harnessupdate.ErrUnknown) || ctx.Err() != nil {
		return nil, harnessVersionErr(err)
	}
	out, err := a.harnessVersionList(ctx, svc)
	if err != nil {
		return nil, err
	}
	return gen.CheckHarnessVersions200JSONResponse(out), nil
}

// UpdateHarnessVersionSettings implements gen.StrictServerInterface.
func (a *API) UpdateHarnessVersionSettings(ctx context.Context, req gen.UpdateHarnessVersionSettingsRequestObject) (gen.UpdateHarnessVersionSettingsResponseObject, error) {
	svc, err := a.harnessVersions(ctx)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errStatus(http.StatusBadRequest, "missing body")
	}
	st, err := svc.SetAutoUpdate(ctx, req.HarnessId, req.Body.AutoUpdate)
	if err != nil {
		return nil, harnessVersionErr(err)
	}
	return gen.UpdateHarnessVersionSettings200JSONResponse(apiHarnessVersion(st)), nil
}

// UpdateHarness implements gen.StrictServerInterface.
func (a *API) UpdateHarness(ctx context.Context, req gen.UpdateHarnessRequestObject) (gen.UpdateHarnessResponseObject, error) {
	svc, err := a.harnessVersions(ctx)
	if err != nil {
		return nil, err
	}
	st, err := svc.Update(ctx, req.HarnessId)
	if errors.Is(err, harnessupdate.ErrUnknown) || errors.Is(err, harnessupdate.ErrNoRelease) {
		return nil, harnessVersionErr(err)
	}
	if err != nil {
		return nil, errStatus(http.StatusBadGateway, err.Error())
	}
	return gen.UpdateHarness200JSONResponse(apiHarnessVersion(st)), nil
}

// UseImageHarnessVersion implements gen.StrictServerInterface.
func (a *API) UseImageHarnessVersion(ctx context.Context, req gen.UseImageHarnessVersionRequestObject) (gen.UseImageHarnessVersionResponseObject, error) {
	svc, err := a.harnessVersions(ctx)
	if err != nil {
		return nil, err
	}
	st, err := svc.UseImage(ctx, req.HarnessId)
	if err != nil {
		return nil, harnessVersionErr(err)
	}
	return gen.UseImageHarnessVersion200JSONResponse(apiHarnessVersion(st)), nil
}
