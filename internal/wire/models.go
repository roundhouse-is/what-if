package wire

import (
	"context"
	"encoding/json"
	"slices"
)

// ListModels discovers decision-capable models from GET /v1/models, falling back to
// GET /typesafe/v1/models and GET /v1/systemone/models when unavailable.
func (c *Client) ListModels(ctx context.Context, baseURL, apiKey string) ([]ModelInfo, error) {
	ctx = withWireCallMeta(ctx, "models", "")
	urlStr, err := endpointURL(baseURL, "/v1/models")
	if err != nil {
		return nil, err
	}
	resp, err := c.doJSON(ctx, "GET", urlStr, apiKey, nil)
	if err == nil {
		models, perr := parseOpenAIModels(resp.Body)
		if perr == nil && len(models) > 0 {
			return models, nil
		}
	} else if !IsNotFoundOrUnimplemented(err) {
		return nil, err
	}

	for _, fallbackPath := range []string{"/typesafe/v1/models", "/v1/systemone/models"} {
		fbURL, ferr := endpointURL(baseURL, fallbackPath)
		if ferr != nil {
			continue
		}
		fbResp, rerr := c.doJSON(ctx, "GET", fbURL, apiKey, nil)
		if rerr != nil {
			continue
		}
		if models, perr := parseTypeSafeModels(fbResp.Body); perr == nil && len(models) > 0 {
			return models, nil
		}
	}

	if err != nil {
		return nil, err
	}
	return nil, nil
}

func parseOpenAIModels(body []byte) ([]ModelInfo, error) {
	var raw struct {
		Data []struct {
			ID           string          `json:"id"`
			OwnedBy      string          `json:"owned_by"`
			Capabilities json.RawMessage `json:"capabilities"`
			Caps         *struct {
				Decision *bool `json:"decision"`
			} `json:"caps"`
			Roundhouse *struct {
				State      string   `json:"state"`
				Modalities []string `json:"modalities"`
				Caps       *struct {
					Decision *bool `json:"decision"`
				} `json:"caps"`
			} `json:"roundhouse"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}

	hasMetadata := false
	parsed := make([]ModelInfo, 0, len(raw.Data))
	for _, entry := range raw.Data {
		info := ModelInfo{
			ID:      entry.ID,
			OwnedBy: entry.OwnedBy,
		}
		if len(entry.Capabilities) > 0 {
			var rawCaps any
			if err := json.Unmarshal(entry.Capabilities, &rawCaps); err != nil {
				return nil, err
			}
			switch caps := rawCaps.(type) {
			case []any:
				var capsList []string
				if err := json.Unmarshal(entry.Capabilities, &capsList); err != nil {
					return nil, err
				}
				info.Capabilities = capsList
				if len(capsList) > 0 {
					hasMetadata = true
					if slices.Contains(capsList, "systemone") || slices.Contains(capsList, "decision") {
						info.Decision = true
					}
				}
			case map[string]any:
				if len(caps) > 0 {
					hasMetadata = true
				}
				if caps["decision"] == true || caps["systemone"] == true {
					info.Decision = true
				}
			}
		}
		if entry.Caps != nil && entry.Caps.Decision != nil {
			hasMetadata = true
			if *entry.Caps.Decision {
				info.Decision = true
			}
		}
		if entry.Roundhouse != nil {
			info.State = entry.Roundhouse.State
			info.Modalities = entry.Roundhouse.Modalities
			if entry.Roundhouse.Caps != nil && entry.Roundhouse.Caps.Decision != nil {
				hasMetadata = true
				if *entry.Roundhouse.Caps.Decision {
					info.Decision = true
				}
			}
		}
		parsed = append(parsed, info)
	}

	if !hasMetadata {
		for i := range parsed {
			parsed[i].Decision = true
		}
		return parsed, nil
	}

	filtered := make([]ModelInfo, 0, len(parsed))
	for _, m := range parsed {
		if m.Decision {
			filtered = append(filtered, m)
		}
	}
	return filtered, nil
}

func parseTypeSafeModels(body []byte) ([]ModelInfo, error) {
	var raw struct {
		Models []struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Modalities  []string `json:"modalities"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := make([]ModelInfo, 0, len(raw.Models))
	for _, m := range raw.Models {
		if m.Name == "" {
			continue
		}
		out = append(out, ModelInfo{
			ID:          m.Name,
			Description: m.Description,
			Modalities:  m.Modalities,
			Decision:    true,
		})
	}
	return out, nil
}
