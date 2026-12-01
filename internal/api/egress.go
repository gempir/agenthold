package api

import (
	"bytes"
	"context"

	"github.com/gempir/agenthold/internal/api/gen"
)

// GetEgressCA implements gen.StrictServerInterface.
func (a *API) GetEgressCA(ctx context.Context, _ gen.GetEgressCARequestObject) (gen.GetEgressCAResponseObject, error) {
	pem, err := a.Node.CACertificate(ctx)
	if err != nil {
		return nil, err
	}
	return gen.GetEgressCA200ApplicationxPemFileResponse{Body: bytes.NewReader(pem), ContentLength: int64(len(pem))}, nil
}
