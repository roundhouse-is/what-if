package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/roundhouse-is/what-if/internal/wire"
)

const (
	// SchemaVersion is the supported Decision Pack schema version.
	SchemaVersion = "1"
	// MaxPackBytes caps individual TOML/JSON pack file size (256 KiB).
	MaxPackBytes = 256 << 10
	// MaxQuestions caps questions per pack to match upstream System One bounds.
	MaxQuestions = 400
	minChoices   = 2
	maxChoices   = 255
	minLevels    = 2
	maxLevels    = 10
)

var (
	rePackName   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	reQuestionID = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Outcome describes an evaluated Decision Pack attachment and pass/fail verdict.
type Outcome struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	SHA256  string `json:"sha256"`
	Verdict string `json:"verdict,omitempty"`
}

// Summary provides metadata about a loaded Decision Pack for discovery APIs.
type Summary struct {
	Name          string `json:"name"`
	Version       string `json:"version,omitempty"`
	Description   string `json:"description,omitempty"`
	SHA256        string `json:"sha256"`
	QuestionCount int    `json:"question_count"`
	HasPassIf     bool   `json:"has_pass_if,omitempty"`
	HasStage2     bool   `json:"has_stage2,omitempty"`
	Model         string `json:"model,omitempty"`
	EscalateTo    string `json:"escalate_to,omitempty"`
	Stage2Model   string `json:"stage2_model,omitempty"`
}

// PackQuestion pairs a standard wire.Question with applicability gating and stage funnel metadata.
type PackQuestion struct {
	Question wire.Question `json:"question"`
	When     string        `json:"when,omitempty"`
	Stage    int           `json:"stage,omitempty"`
	whenAST  *Expr
}

// Pack represents a validated, ordered, content-digested Decision Pack rubric.
type Pack struct {
	SchemaVersion string                         `json:"schema_version"`
	Name          string                         `json:"name"`
	Version       string                         `json:"version,omitempty"`
	Description   string                         `json:"description,omitempty"`
	Model         string                         `json:"model,omitempty"`
	EscalateTo    string                         `json:"escalate_to,omitempty"`
	Stage2Model   string                         `json:"stage2_model,omitempty"`
	MinConfidence *float64                       `json:"min_confidence,omitempty"`
	PassIf        string                         `json:"pass_if,omitempty"`
	Questions     *wire.OrderedMap[PackQuestion] `json:"questions"`
	SHA256        string                         `json:"sha256"`
	TopoOrder     []string                       `json:"-"`
	passAST       *Expr
}

// WireQuestions returns all pack questions in declaration order.
func (p *Pack) WireQuestions() *wire.OrderedMap[wire.Question] {
	return p.filterQuestions(0)
}

// Stage1Questions returns stage 1 questions in declaration order.
func (p *Pack) Stage1Questions() *wire.OrderedMap[wire.Question] {
	return p.filterQuestions(1)
}

// Stage2Questions returns stage 2 questions in declaration order.
func (p *Pack) Stage2Questions() *wire.OrderedMap[wire.Question] {
	return p.filterQuestions(2)
}

func (p *Pack) filterQuestions(stage int) *wire.OrderedMap[wire.Question] {
	out := wire.NewOrderedMap[wire.Question]()
	if p == nil || p.Questions == nil {
		return out
	}
	for _, entry := range p.Questions.Entries {
		if stage == 0 || entry.Value.EffectiveStage() == stage {
			out.Set(entry.Key, entry.Value.Question)
		}
	}
	return out
}

// EffectiveStage returns normalized stage number (1 or 2).
func (pq PackQuestion) EffectiveStage() int {
	if pq.Stage == 2 {
		return 2
	}
	return 1
}

// HasStage2 reports whether any question in p belongs to batch funnel stage 2.
func (p *Pack) HasStage2() bool {
	if p == nil || p.Questions == nil {
		return false
	}
	for _, entry := range p.Questions.Entries {
		if entry.Value.EffectiveStage() == 2 {
			return true
		}
	}
	return false
}

// OutcomeHeader returns a pack Outcome without a verdict populated yet.
func (p *Pack) OutcomeHeader() *Outcome {
	if p == nil {
		return nil
	}
	return &Outcome{
		Name:    p.Name,
		Version: p.Version,
		SHA256:  p.SHA256,
	}
}

// Summary returns public discovery metadata for p.
func (p *Pack) Summary() Summary {
	return Summary{
		Name:          p.Name,
		Version:       p.Version,
		Description:   p.Description,
		SHA256:        p.SHA256,
		QuestionCount: p.Questions.Len(),
		HasPassIf:     strings.TrimSpace(p.PassIf) != "",
		HasStage2:     p.HasStage2(),
		Model:         p.Model,
		EscalateTo:    p.EscalateTo,
		Stage2Model:   p.Stage2Model,
	}
}

type jsonResourceQuestion struct {
	Type          string   `json:"type"`
	Instructions  any      `json:"instructions"`
	Criteria      any      `json:"criteria,omitempty"`
	MinConfidence *float64 `json:"min_confidence,omitempty"`
	When          string   `json:"when,omitempty"`
	Stage         int      `json:"stage,omitempty"`
}

type canonicalPackDoc struct {
	SchemaVersion string                                 `json:"schema_version"`
	Name          string                                 `json:"name"`
	Version       string                                 `json:"version,omitempty"`
	Description   string                                 `json:"description,omitempty"`
	Model         string                                 `json:"model,omitempty"`
	EscalateTo    string                                 `json:"escalate_to,omitempty"`
	Stage2Model   string                                 `json:"stage2_model,omitempty"`
	MinConfidence *float64                               `json:"min_confidence,omitempty"`
	PassIf        string                                 `json:"pass_if,omitempty"`
	Questions     *wire.OrderedMap[jsonResourceQuestion] `json:"questions"`
	SHA256        string                                 `json:"sha256,omitempty"`
}

// CanonicalJSON serializes p into deterministic JSON (suitable for pack:// resources and hashing).
func (p *Pack) CanonicalJSON() ([]byte, error) {
	return p.marshalCanonical(true)
}

func (p *Pack) marshalCanonical(includeDigest bool) ([]byte, error) {
	qs := wire.NewOrderedMap[jsonResourceQuestion]()
	if p.Questions != nil {
		for _, entry := range p.Questions.Entries {
			q := entry.Value.Question
			rq := jsonResourceQuestion{
				Type:          q.Type,
				Instructions:  q.Instructions,
				MinConfidence: q.MinConfidence,
				When:          entry.Value.When,
				Stage:         entry.Value.EffectiveStage(),
			}
			switch q.Type {
			case "noul":
				if q.NoulCriteria != nil {
					rq.Criteria = q.NoulCriteria
				}
			case "choice":
				rq.Criteria = q.ChoiceCriteria
			case "score":
				rq.Criteria = q.ScoreCriteria
			case "span":
				rq.Criteria = q.SpanCriteria
			}
			qs.Set(entry.Key, rq)
		}
	}
	doc := canonicalPackDoc{
		SchemaVersion: p.SchemaVersion,
		Name:          p.Name,
		Version:       p.Version,
		Description:   p.Description,
		Model:         p.Model,
		EscalateTo:    p.EscalateTo,
		Stage2Model:   p.Stage2Model,
		MinConfidence: p.MinConfidence,
		PassIf:        p.PassIf,
		Questions:     qs,
	}
	if includeDigest {
		doc.SHA256 = p.SHA256
	}
	return json.MarshalIndent(doc, "", "  ")
}

// Compile validates all pack fields, compiles when and pass_if ASTs,
// computes topological order (rejecting cycles), and populates SHA256.
func (p *Pack) Compile(enableSpans bool) error {
	if p == nil {
		return errors.New("pack must not be nil")
	}
	p.SchemaVersion = strings.TrimSpace(p.SchemaVersion)
	if p.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schema_version %q (expected %q)", p.SchemaVersion, SchemaVersion)
	}
	p.Name = strings.TrimSpace(p.Name)
	if !rePackName.MatchString(p.Name) {
		return fmt.Errorf("invalid pack name %q: must match %s", p.Name, rePackName.String())
	}
	p.Version = strings.TrimSpace(p.Version)
	p.Description = strings.TrimSpace(p.Description)
	p.Model = strings.TrimSpace(p.Model)
	p.EscalateTo = strings.TrimSpace(p.EscalateTo)
	if p.EscalateTo != "" {
		switch strings.ToLower(p.EscalateTo) {
		case "fast", "accurate", "omni":
			p.EscalateTo = strings.ToLower(p.EscalateTo)
		default:
			return fmt.Errorf("pack %q escalate_to %q must be fast, accurate, or omni", p.Name, p.EscalateTo)
		}
	}
	p.Stage2Model = strings.TrimSpace(p.Stage2Model)
	p.PassIf = strings.TrimSpace(p.PassIf)
	if p.MinConfidence != nil && (*p.MinConfidence < 0 || *p.MinConfidence > 1) {
		return fmt.Errorf("pack %q min_confidence must be in [0, 1], got %g", p.Name, *p.MinConfidence)
	}

	if p.Questions == nil || p.Questions.Len() == 0 {
		return fmt.Errorf("pack %q must declare at least 1 question", p.Name)
	}
	if p.Questions.Len() > MaxQuestions {
		return fmt.Errorf("pack %q has too many questions (%d > %d)", p.Name, p.Questions.Len(), MaxQuestions)
	}

	qTypes := make(map[string]string, p.Questions.Len())
	stageMap := make(map[string]int, p.Questions.Len())
	hasStage1 := false
	hasStage2 := false
	hasStage2When := false

	for i := range p.Questions.Entries {
		entry := &p.Questions.Entries[i]
		id := strings.TrimSpace(entry.Key)
		if !reQuestionID.MatchString(id) || isReservedKeyword(id) {
			return fmt.Errorf("pack %q invalid question id %q", p.Name, entry.Key)
		}
		entry.Key = id
		q := &entry.Value.Question
		q.Type = strings.ToLower(strings.TrimSpace(q.Type))
		if q.Type == "roundhouse.span" {
			q.Type = "span"
		}
		if err := validatePackQuestion(p.Name, id, *q, enableSpans); err != nil {
			return err
		}

		entry.Value.When = strings.TrimSpace(entry.Value.When)
		switch entry.Value.Stage {
		case 0, 1:
			entry.Value.Stage = 1
			hasStage1 = true
		case 2:
			hasStage2 = true
			if entry.Value.When != "" {
				hasStage2When = true
			}
		default:
			return fmt.Errorf("pack %q question %q invalid stage %d (expected 1 or 2)", p.Name, id, entry.Value.Stage)
		}
		qTypes[id] = q.Type
		stageMap[id] = entry.Value.Stage
	}

	if hasStage2 && !hasStage1 {
		return fmt.Errorf("pack %q stage 2 requires at least one stage 1 question", p.Name)
	}
	if hasStage2 && !hasStage2When {
		return fmt.Errorf("pack %q stage 2 requires at least one stage 2 question with a non-empty when predicate", p.Name)
	}

	deps := make(map[string][]string, p.Questions.Len())
	for i := range p.Questions.Entries {
		entry := &p.Questions.Entries[i]
		id := entry.Key
		if entry.Value.When == "" {
			continue
		}
		ast, err := CompileExpr(entry.Value.When, qTypes)
		if err != nil {
			return fmt.Errorf("pack %q question %q when expression: %w", p.Name, id, err)
		}
		entry.Value.whenAST = ast
		for _, dep := range ast.ReferencedIDs() {
			if dep == id {
				return fmt.Errorf("pack %q question %q when expression cannot reference itself", p.Name, id)
			}
			if entry.Value.Stage == 1 && stageMap[dep] == 2 {
				return fmt.Errorf("pack %q stage 1 question %q cannot reference stage 2 question %q in when", p.Name, id, dep)
			}
			deps[id] = append(deps[id], dep)
		}
	}

	order, err := topoSort(p.Questions.Keys(), deps)
	if err != nil {
		return fmt.Errorf("pack %q: %w", p.Name, err)
	}
	p.TopoOrder = order

	if p.PassIf != "" {
		ast, err := CompileExpr(p.PassIf, qTypes)
		if err != nil {
			return fmt.Errorf("pack %q pass_if expression: %w", p.Name, err)
		}
		p.passAST = ast
	}

	digestBytes, err := p.marshalCanonical(false)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(digestBytes)
	p.SHA256 = "sha256:" + hex.EncodeToString(sum[:])
	return nil
}

func validatePackQuestion(packName, id string, q wire.Question, enableSpans bool) error {
	if q.MinConfidence != nil && (*q.MinConfidence < 0 || *q.MinConfidence > 1) {
		return fmt.Errorf("pack %q question %q min_confidence must be in [0, 1], got %g", packName, id, *q.MinConfidence)
	}
	if q.Instructions == nil {
		return fmt.Errorf("pack %q question %q instructions are required", packName, id)
	}
	if s, ok := q.Instructions.(string); ok && strings.TrimSpace(s) == "" {
		return fmt.Errorf("pack %q question %q instructions must not be empty", packName, id)
	}
	switch q.Type {
	case "noul":
		return nil
	case "choice":
		n := q.ChoiceCriteria.Len()
		if n < minChoices || n > maxChoices {
			return fmt.Errorf("pack %q choice question %q must have %d to %d options, got %d", packName, id, minChoices, maxChoices, n)
		}
		return nil
	case "score":
		n := len(q.ScoreCriteria)
		if n < minLevels || n > maxLevels {
			return fmt.Errorf("pack %q score question %q must have %d to %d levels, got %d", packName, id, minLevels, maxLevels, n)
		}
		return nil
	case "span":
		if !enableSpans {
			return fmt.Errorf("pack %q span question %q is disabled; set enable_spans = true", packName, id)
		}
		n := q.SpanCriteria.Len()
		if n < 1 || n > maxChoices {
			return fmt.Errorf("pack %q span question %q must have 1 to %d labels, got %d", packName, id, maxChoices, n)
		}
		return nil
	default:
		return fmt.Errorf("pack %q question %q unsupported type %q", packName, id, q.Type)
	}
}

func topoSort(declOrder []string, deps map[string][]string) ([]string, error) {
	declRank := make(map[string]int, len(declOrder))
	inDegree := make(map[string]int, len(declOrder))
	dependents := make(map[string][]string, len(declOrder))
	for i, id := range declOrder {
		declRank[id] = i
		inDegree[id] = 0
	}
	for id, depList := range deps {
		seenDep := make(map[string]bool, len(depList))
		for _, dep := range depList {
			if seenDep[dep] {
				continue
			}
			seenDep[dep] = true
			inDegree[id]++
			dependents[dep] = append(dependents[dep], id)
		}
	}

	var ready []string
	for _, id := range declOrder {
		if inDegree[id] == 0 {
			ready = append(ready, id)
		}
	}

	order := make([]string, 0, len(declOrder))
	for len(ready) > 0 {
		slices.SortFunc(ready, func(a, b string) int {
			return declRank[a] - declRank[b]
		})
		cur := ready[0]
		ready = ready[1:]
		order = append(order, cur)
		for _, next := range dependents[cur] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
			}
		}
	}
	if len(order) != len(declOrder) {
		return nil, errors.New("cycle detected in question when dependencies")
	}
	return order, nil
}

func isReservedKeyword(id string) bool {
	switch id {
	case "true", "false", "in":
		return true
	default:
		return false
	}
}
