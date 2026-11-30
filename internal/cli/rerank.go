package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/decide"
)

func newRerankCmd(flags *PersistentFlags) *cobra.Command {
	var query string
	var docs []string
	var docsFile string
	var topN int
	var returnDocs bool
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "rerank",
		Short: "Rank candidate documents against a query",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := loadService(flags)
			if err != nil {
				return err
			}
			defer func() { _ = svc.Close() }()
			allDocs := append([]string(nil), docs...)
			if docsFile != "" {
				fileDocs, err := readDocsFile(docsFile)
				if err != nil {
					return err
				}
				allDocs = append(allDocs, fileDocs...)
			}

			var topNPtr *int
			if cmd.Flags().Changed("top-n") {
				topNPtr = &topN
			}

			res, err := svc.Rerank(cmd.Context(), query, allDocs, topNPtr, returnDocs, flags.Model)
			if err != nil {
				return err
			}

			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), res)
			}

			out := cmd.OutOrStdout()
			tier := res.Tier
			if tier == "" {
				tier = "-"
			}
			_, _ = fmt.Fprintf(out, "model=%s  tier=%s  hits=%d  tokens=%d  latency=%.1fms\n", res.Model, tier, len(res.Results), res.Usage.TotalTokens, res.Meta.LatencyMS)
			tw := newTabWriter(out)
			if returnDocs {
				_, _ = fmt.Fprintln(tw, "RANK\tINDEX\tSCORE\tDOCUMENT")
			} else {
				_, _ = fmt.Fprintln(tw, "RANK\tINDEX\tSCORE")
			}
			for i, hit := range res.Results {
				if returnDocs {
					_, _ = fmt.Fprintf(tw, "%d\t%d\t%.4f\t%s\n", i+1, hit.Index, hit.RelevanceScore, hit.Document)
				} else {
					_, _ = fmt.Fprintf(tw, "%d\t%d\t%.4f\n", i+1, hit.Index, hit.RelevanceScore)
				}
			}
			_ = tw.Flush()
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&query, "query", "", "Query string or ranking criterion")
	f.StringArrayVar(&docs, "doc", nil, "Candidate document text (repeatable)")
	f.StringVar(&docsFile, "docs-file", "", "File of candidate documents (JSON array or newline-delimited)")
	f.IntVar(&topN, "top-n", 0, "Maximum ranked results to return")
	f.BoolVar(&returnDocs, "return-documents", false, "Include document text in output")
	f.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func readDocsFile(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read docs file %q: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var rawDocs []json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &rawDocs); err != nil {
			return nil, fmt.Errorf("parse JSON docs file %q: %w", path, err)
		}
		docs, err := decide.NormalizeRerankDocuments(rawDocs)
		if err != nil {
			return nil, fmt.Errorf("parse JSON docs file %q: %w", path, err)
		}
		return docs, nil
	}
	lines := strings.Split(trimmed, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out, nil
}
