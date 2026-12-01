package mcpserver

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/roundhouse-is/what-if/internal/decide"
)

const packScheme = "pack://"

func registerPackResources(srv *mcp.Server, svc *decide.Service) error {
	if srv == nil || svc == nil || svc.Packs == nil || svc.Packs.Len() == 0 {
		return nil
	}
	for _, name := range svc.Packs.Names() {
		p, ok := svc.Packs.Get(name)
		if !ok {
			continue
		}
		canon, err := p.CanonicalJSON()
		if err != nil {
			return fmt.Errorf("serialize pack %q: %w", name, err)
		}
		uri := packScheme + p.Name
		res := &mcp.Resource{
			URI:         uri,
			Name:        p.Name,
			Title:       p.Name + " Decision Pack",
			Description: p.Description,
			MIMEType:    "application/json",
			Size:        int64(len(canon)),
		}
		text := string(canon)
		srv.AddResource(res, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			if req == nil || req.Params == nil || req.Params.URI != uri {
				gotURI := ""
				if req != nil && req.Params != nil {
					gotURI = req.Params.URI
				}
				return nil, mcp.ResourceNotFoundError(gotURI)
			}
			return &mcp.ReadResourceResult{
				Contents: []*mcp.ResourceContents{
					{
						URI:      uri,
						MIMEType: "application/json",
						Text:     text,
					},
				},
			}, nil
		})
	}
	return nil
}
