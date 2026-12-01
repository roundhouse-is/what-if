package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
)

const rerankChunkSize = 64

type rerankRequest struct {
	Model           string   `json:"model"`
	Query           string   `json:"query"`
	Documents       []string `json:"documents"`
	TopN            *int     `json:"top_n,omitempty"`
	ReturnDocuments bool     `json:"return_documents,omitempty"`
}

type rerankWireResponse struct {
	Model   string `json:"model"`
	Results []struct {
		Index          int     `json:"index"`
		RelevanceScore float64 `json:"relevance_score"`
		Document       *struct {
			Text string `json:"text"`
		} `json:"document,omitempty"`
	} `json:"results"`
	Usage struct {
		InputTokens  int64 `json:"input_tokens"`
		PromptTokens int64 `json:"prompt_tokens"`
		OutputTokens int64 `json:"output_tokens"`
		TotalTokens  int64 `json:"total_tokens"`
	} `json:"usage"`
}

// Rerank queries POST /v1/rerank and falls back to chunked System One noul checks
// if the endpoint returns HTTP 404, 405, or 501, honoring VCR cassettes and local cache.
func (c *Client) Rerank(ctx context.Context, target config.ResolvedTarget, query string, docs []string, topN *int, returnDocs bool) (RerankReply, error) {
	if len(docs) == 0 {
		return RerankReply{}, errors.New("documents must not be empty")
	}

	if c.Cassette != nil && c.Cassette.Mode() == "replay" {
		digest, err := ComputeRerankDigest(target, query, docs, topN, returnDocs)
		if err != nil {
			return RerankReply{}, err
		}
		reply, ok, err := c.Cassette.LookupRerank(digest)
		if err != nil {
			return RerankReply{}, err
		}
		if !ok {
			return RerankReply{}, fmt.Errorf("vcr replay miss for %s (op=rerank, model=%s, docs=%d)", digest, target.Model, len(docs))
		}
		c.notifyCache("vcr_replay")
		return reply, nil
	}

	if c.Cassette != nil && c.Cassette.Mode() == "record" {
		digest, err := ComputeRerankDigest(target, query, docs, topN, returnDocs)
		if err != nil {
			return RerankReply{}, err
		}
		reply, err := c.rerankNetwork(ctx, target, query, docs, topN, returnDocs)
		if err != nil {
			return RerankReply{}, err
		}
		if err := c.Cassette.RecordRerank(digest, target.Model, reply); err != nil {
			return RerankReply{}, err
		}
		c.notifyCache("vcr_record")
		return reply, nil
	}

	if c.Cache != nil {
		digest, err := ComputeRerankDigest(target, query, docs, topN, returnDocs)
		if err == nil {
			if reply, ok := c.Cache.GetRerank(digest); ok {
				c.notifyCache("hit")
				return reply, nil
			}
			c.notifyCache("miss")
		}
		reply, netErr := c.rerankNetwork(ctx, target, query, docs, topN, returnDocs)
		if netErr != nil {
			return RerankReply{}, netErr
		}
		if err == nil && reply.Meta.Calibrated {
			_ = c.Cache.PutRerank(digest, reply)
		}
		return reply, nil
	}

	return c.rerankNetwork(ctx, target, query, docs, topN, returnDocs)
}

func (c *Client) rerankNetwork(ctx context.Context, target config.ResolvedTarget, query string, docs []string, topN *int, returnDocs bool) (RerankReply, error) {
	urlStr, err := endpointURL(target.BaseURL, "/v1/rerank")
	if err != nil {
		return RerankReply{}, err
	}

	reqBody := rerankRequest{
		Model:           target.Model,
		Query:           query,
		Documents:       docs,
		TopN:            topN,
		ReturnDocuments: returnDocs,
	}

	resp, err := c.doJSON(withWireCallMeta(ctx, "rerank", target.Tier), "POST", urlStr, target.APIKey, reqBody)
	if err == nil {
		var parsed rerankWireResponse
		if uerr := json.Unmarshal(resp.Body, &parsed); uerr != nil {
			return RerankReply{}, fmt.Errorf("decode rerank response: %w", uerr)
		}
		results := make([]RerankResult, 0, len(parsed.Results))
		for _, r := range parsed.Results {
			res := RerankResult{
				Index:          r.Index,
				RelevanceScore: r.RelevanceScore,
			}
			if returnDocs {
				if r.Document != nil {
					res.Document = r.Document.Text
				} else if r.Index >= 0 && r.Index < len(docs) {
					res.Document = docs[r.Index]
				}
			}
			results = append(results, res)
		}
		if topN != nil && *topN > 0 && len(results) > *topN {
			results = results[:*topN]
		}
		meta := extractMeta("rerank", urlStr, resp)
		if meta.ScoreKind == "" {
			meta.ScoreKind = "cross-encoder"
		}
		inTok := parsed.Usage.InputTokens
		if inTok == 0 {
			inTok = parsed.Usage.PromptTokens
		}
		if inTok == 0 && parsed.Usage.TotalTokens > 0 && parsed.Usage.OutputTokens == 0 {
			inTok = parsed.Usage.TotalTokens
		}
		usage := Usage{
			InputTokens:  inTok,
			OutputTokens: parsed.Usage.OutputTokens,
			TotalTokens:  parsed.Usage.TotalTokens,
		}.Normalized()
		return RerankReply{
			Model:   firstString(parsed.Model, target.Model),
			Tier:    target.Tier,
			Results: results,
			Usage:   usage,
			Meta:    meta,
		}, nil
	}

	if !IsNotFoundOrUnimplemented(err) {
		return RerankReply{}, err
	}

	return c.rerankViaNoul(ctx, target, query, docs, topN, returnDocs)
}

func (c *Client) rerankViaNoul(ctx context.Context, target config.ResolvedTarget, query string, docs []string, topN *int, returnDocs bool) (RerankReply, error) {
	started := time.Now()
	scores := make([]RerankResult, 0, len(docs))
	var totalIn, totalOut, totalTok int64
	var lastModel string
	var lastMeta ReplyMeta
	allCalibrated := true

	for start := 0; start < len(docs); start += rerankChunkSize {
		end := min(start+rerankChunkSize, len(docs))
		qs := NewOrderedMap[Question]()
		for idx := start; idx < end; idx++ {
			instrObj := map[string]string{
				"task":     "Is this document relevant to the query?",
				"document": docs[idx],
			}
			key := fmt.Sprintf("d%d", idx)
			qs.Set(key, Question{
				Type:         "noul",
				Instructions: instrObj,
			})
		}

		reply, err := c.decideNetwork(ctx, target, Ask{
			Model:     target.Model,
			State:     query,
			HasState:  true,
			Questions: qs,
		})
		if err != nil {
			return RerankReply{}, err
		}
		lastModel = reply.Model
		lastMeta = reply.Meta
		if !reply.Meta.Calibrated {
			allCalibrated = false
		}
		totalIn += reply.Usage.InputTokens
		totalOut += reply.Usage.OutputTokens
		totalTok += reply.Usage.TotalTokens

		for idx := start; idx < end; idx++ {
			key := fmt.Sprintf("d%d", idx)
			ans, ok := reply.Answers.Get(key)
			if !ok || ans.Noul == nil {
				return RerankReply{}, fmt.Errorf("missing noul score for document %d", idx)
			}
			res := RerankResult{
				Index:          idx,
				RelevanceScore: *ans.Noul,
			}
			if returnDocs {
				res.Document = docs[idx]
			}
			scores = append(scores, res)
		}
	}

	sort.Slice(scores, func(i, j int) bool {
		if scores[i].RelevanceScore == scores[j].RelevanceScore {
			return scores[i].Index < scores[j].Index
		}
		return scores[i].RelevanceScore > scores[j].RelevanceScore
	})
	if topN != nil && *topN > 0 && len(scores) > *topN {
		scores = scores[:*topN]
	}

	lastMeta.Calibrated = allCalibrated
	lastMeta.ScoreKind = "noul"
	lastMeta.LatencyMS = round2(float64(time.Since(started).Microseconds()) / 1000.0)
	lastMeta.Warnings = append(lastMeta.Warnings, "rerank_noul_fallback")

	return RerankReply{
		Model:   firstString(lastModel, target.Model),
		Tier:    target.Tier,
		Results: scores,
		Usage: Usage{
			InputTokens:  totalIn,
			OutputTokens: totalOut,
			TotalTokens:  totalTok,
		}.Normalized(),
		Meta: lastMeta,
	}, nil
}

func firstString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
