package wire

import (
	"context"
	"fmt"
	"strings"

	"github.com/roundhouse-is/what-if/internal/config"
)

func (c *Client) sendOpenRouter(ctx context.Context, target config.ResolvedTarget, ask Ask) (Reply, error) {
	path := "/api/alpha/decisions"
	if isJevModel(target.Model) {
		path = "/api/v1/systemone"
	}
	urlStr, err := endpointURL(target.BaseURL, path)
	if err != nil {
		return Reply{}, err
	}

	qs, err := buildSystemOneQuestions(ask.Questions)
	if err != nil {
		return Reply{}, err
	}

	var stateVal any
	if len(ask.Media) > 0 {
		parts := make([]map[string]any, 0, len(ask.Media)+1)
		if ask.HasState && ask.State != nil {
			txt, err := stringifyContent(ask.State)
			if err != nil {
				return Reply{}, err
			}
			if txt != "" {
				parts = append(parts, map[string]any{"type": "text", "text": txt})
			}
		}
		for _, m := range ask.Media {
			switch m.Kind {
			case "image":
				parts = append(parts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]string{"url": m.DataURL()},
				})
			case "audio":
				parts = append(parts, map[string]any{
					"type":        "input_audio",
					"input_audio": map[string]string{"data": m.Base64(), "format": "wav"},
				})
			case "video":
				parts = append(parts, map[string]any{
					"type":      "video_url",
					"video_url": map[string]string{"url": m.DataURL()},
				})
			default:
				return Reply{}, fmt.Errorf("openrouter dialect does not support %s media (%s)", m.Kind, m.MIME)
			}
		}
		stateVal = parts
	} else if ask.HasState {
		stateVal = ask.State
	} else {
		stateVal = ""
	}

	payload := map[string]any{
		"model":     target.Model,
		"state":     stateVal,
		"questions": qs,
	}
	resp, err := c.doJSON(ctx, "POST", urlStr, target.APIKey, payload)
	if err != nil {
		return Reply{}, err
	}
	reply, err := parseSystemOneReply(resp.Body, ask.Questions)
	if err != nil {
		return Reply{}, err
	}
	reply.Meta = extractMeta("openrouter", urlStr, resp)
	return reply, nil
}

func isJevModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(m, "jev-") ||
		strings.HasPrefix(m, "typesafe/jev-") ||
		strings.HasPrefix(m, "~typesafe/jev-")
}

func (c *Client) sendLiquid(ctx context.Context, target config.ResolvedTarget, ask Ask) (Reply, error) {
	urlStr, err := endpointURL(target.BaseURL, "/decisions/v1/systemone")
	if err != nil {
		return Reply{}, err
	}
	qs, err := buildSystemOneQuestions(ask.Questions)
	if err != nil {
		return Reply{}, err
	}

	stateVal := ask.State
	if !ask.HasState {
		if len(ask.Media) > 0 {
			stateVal = nil
		} else {
			stateVal = ""
		}
	}

	var images []string
	var audioParts []map[string]string
	for _, m := range ask.Media {
		switch m.Kind {
		case "image":
			images = append(images, m.DataURL())
		case "audio":
			audioParts = append(audioParts, map[string]string{
				"type": "audio",
				"data": m.Base64(),
			})
		default:
			return Reply{}, fmt.Errorf("liquid dialect supports image and WAV audio only; got %s (%s)", m.Kind, m.MIME)
		}
	}

	payload := map[string]any{
		"model":     target.Model,
		"state":     stateVal,
		"questions": qs,
	}
	if len(images) > 0 {
		payload["images"] = images
	}
	if len(audioParts) > 0 {
		payload["media"] = audioParts
	}

	resp, err := c.doJSON(ctx, "POST", urlStr, target.APIKey, payload)
	if err != nil {
		return Reply{}, err
	}
	reply, err := parseSystemOneReply(resp.Body, ask.Questions)
	if err != nil {
		return Reply{}, err
	}
	reply.Meta = extractMeta("liquid", urlStr, resp)
	return reply, nil
}
