package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/roundhouse-is/what-if/internal/wire"
)

// Registry holds validated Decision Packs indexed by unique name.
type Registry struct {
	packs map[string]*Pack
}

// EmptyRegistry constructs an empty Registry.
func EmptyRegistry() *Registry {
	return &Registry{packs: make(map[string]*Pack)}
}

// Get retrieves a loaded Decision Pack by name.
func (r *Registry) Get(name string) (*Pack, bool) {
	if r == nil || r.packs == nil {
		return nil, false
	}
	p, ok := r.packs[strings.TrimSpace(name)]
	return p, ok
}

// Len returns the number of loaded packs.
func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	return len(r.packs)
}

// Names returns all loaded pack names in sorted order.
func (r *Registry) Names() []string {
	if r == nil || len(r.packs) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.packs))
	for name := range r.packs {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// Summaries returns discovery metadata for all loaded packs sorted by name.
func (r *Registry) Summaries() []Summary {
	names := r.Names()
	if len(names) == 0 {
		return nil
	}
	out := make([]Summary, 0, len(names))
	for _, name := range names {
		out = append(out, r.packs[name].Summary())
	}
	return out
}

// Resolve loads a named pack from r or directly from a .toml/.json file path.
func Resolve(r *Registry, ref string, enableSpans bool) (*Pack, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, errors.New("pack reference must not be empty")
	}
	if p, ok := r.Get(trimmed); ok {
		return p, nil
	}
	lower := strings.ToLower(trimmed)
	if strings.HasSuffix(lower, ".toml") || strings.HasSuffix(lower, ".json") ||
		strings.Contains(trimmed, "/") || strings.Contains(trimmed, `\`) {
		return LoadFile(trimmed, enableSpans)
	}
	return nil, fmt.Errorf("decision pack %q not found", trimmed)
}

// LoadFile reads, parses, and compiles one .toml or .json pack file up to MaxPackBytes.
func LoadFile(path string, enableSpans bool) (*Pack, error) {
	expanded := expandHomePath(path)
	info, err := os.Stat(expanded)
	if err != nil {
		return nil, fmt.Errorf("stat pack %q: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("pack path %q is a directory", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("pack path %q is not a regular file", path)
	}
	if info.Size() > MaxPackBytes {
		return nil, fmt.Errorf("pack %q exceeds %d bytes", path, MaxPackBytes)
	}
	f, err := os.Open(expanded)
	if err != nil {
		return nil, fmt.Errorf("open pack %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxPackBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read pack %q: %w", path, err)
	}
	return ParseBytes(expanded, data, enableSpans)
}

// LoadDirs loads regular .toml and .json files from each existing directory inside
// an os.Root kernel boundary. Missing directories are skipped; later dirs override earlier ones.
func LoadDirs(dirs []string, enableSpans bool) (*Registry, error) {
	reg := EmptyRegistry()
	for _, rawDir := range dirs {
		dir := expandHomePath(rawDir)
		if dir == "" {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("stat pack dir %q: %w", rawDir, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("pack_dirs entry %q is not a directory", rawDir)
		}

		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, fmt.Errorf("open pack dir %q: %w", rawDir, err)
		}

		loadedDir, err := loadDirInsideRoot(root, enableSpans)
		_ = root.Close()
		if err != nil {
			return nil, fmt.Errorf("pack dir %q: %w", rawDir, err)
		}
		for name, p := range loadedDir {
			reg.packs[name] = p
		}
	}
	return reg, nil
}

func loadDirInsideRoot(root *os.Root, enableSpans bool) (map[string]*Pack, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, de := range entries {
		lower := strings.ToLower(de.Name())
		if strings.HasSuffix(lower, ".toml") || strings.HasSuffix(lower, ".json") {
			names = append(names, de.Name())
		}
	}
	slices.Sort(names)

	out := make(map[string]*Pack, len(names))
	for _, name := range names {
		f, err := root.Open(name)
		if err != nil {
			return nil, fmt.Errorf("open %q: %w", name, err)
		}
		st, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return nil, fmt.Errorf("stat %q: %w", name, statErr)
		}
		if !st.Mode().IsRegular() {
			_ = f.Close()
			return nil, fmt.Errorf("%q is not a regular file", name)
		}
		if st.Size() > MaxPackBytes {
			_ = f.Close()
			return nil, fmt.Errorf("%q exceeds %d bytes", name, MaxPackBytes)
		}
		data, readErr := io.ReadAll(io.LimitReader(f, MaxPackBytes+1))
		_ = f.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read %q: %w", name, readErr)
		}
		p, err := ParseBytes(name, data, enableSpans)
		if err != nil {
			return nil, err
		}
		if _, dup := out[p.Name]; dup {
			return nil, fmt.Errorf("duplicate pack name %q in same directory", p.Name)
		}
		out[p.Name] = p
	}
	return out, nil
}

// ParseBytes decodes either .json or .toml raw bytes and compiles the Pack.
func ParseBytes(filename string, data []byte, enableSpans bool) (*Pack, error) {
	if int64(len(data)) > MaxPackBytes {
		return nil, fmt.Errorf("pack %q exceeds %d bytes", filename, MaxPackBytes)
	}
	lower := strings.ToLower(strings.TrimSpace(filename))
	var (
		p   *Pack
		err error
	)
	switch {
	case strings.HasSuffix(lower, ".json"):
		p, err = parseJSONPack(data)
	case strings.HasSuffix(lower, ".toml"):
		p, err = parseTOMLPack(data)
	default:
		return nil, fmt.Errorf("unsupported pack extension for %q (expected .toml or .json)", filename)
	}
	if err != nil {
		return nil, fmt.Errorf("parse pack %q: %w", filename, err)
	}
	if err := p.Compile(enableSpans); err != nil {
		return nil, err
	}
	return p, nil
}

type rawJSONPackDoc struct {
	SchemaVersion string                            `json:"schema_version"`
	Name          string                            `json:"name"`
	Version       string                            `json:"version"`
	Description   string                            `json:"description"`
	Model         string                            `json:"model"`
	EscalateTo    string                            `json:"escalate_to"`
	Stage2Model   string                            `json:"stage2_model"`
	MinConfidence *float64                          `json:"min_confidence"`
	PassIf        string                            `json:"pass_if"`
	SHA256        string                            `json:"sha256"`
	Questions     *wire.OrderedMap[json.RawMessage] `json:"questions"`
}

func parseJSONPack(data []byte) (*Pack, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var raw rawJSONPackDoc
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected trailing tokens after JSON pack")
	}

	qs := wire.NewOrderedMap[PackQuestion]()
	if raw.Questions != nil {
		for _, entry := range raw.Questions.Entries {
			pq, err := decodeJSONPackQuestion(entry.Value)
			if err != nil {
				return nil, fmt.Errorf("question %q: %w", entry.Key, err)
			}
			qs.Set(entry.Key, pq)
		}
	}

	return &Pack{
		SchemaVersion: raw.SchemaVersion,
		Name:          raw.Name,
		Version:       raw.Version,
		Description:   raw.Description,
		Model:         raw.Model,
		EscalateTo:    raw.EscalateTo,
		Stage2Model:   raw.Stage2Model,
		MinConfidence: raw.MinConfidence,
		PassIf:        raw.PassIf,
		Questions:     qs,
	}, nil
}

func decodeJSONPackQuestion(raw json.RawMessage) (PackQuestion, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return PackQuestion{}, err
	}
	if rawMap == nil {
		return PackQuestion{}, errors.New("question must be a JSON object")
	}
	var when string
	if w, ok := rawMap["when"]; ok {
		if err := json.Unmarshal(w, &when); err != nil {
			return PackQuestion{}, fmt.Errorf("invalid when: %w", err)
		}
		delete(rawMap, "when")
	}
	var stage int
	if s, ok := rawMap["stage"]; ok {
		if err := json.Unmarshal(s, &stage); err != nil {
			return PackQuestion{}, fmt.Errorf("invalid stage: %w", err)
		}
		delete(rawMap, "stage")
	}

	qBytes, err := json.Marshal(rawMap)
	if err != nil {
		return PackQuestion{}, err
	}
	// Preserve original key ordering of criteria inside nested JSON objects.
	var critOrder *wire.OrderedMap[any]
	if critRaw, ok := rawMap["criteria"]; ok && len(bytes.TrimSpace(critRaw)) > 0 && bytes.TrimSpace(critRaw)[0] == '{' {
		var om wire.OrderedMap[any]
		if err := json.Unmarshal(critRaw, &om); err == nil {
			critOrder = &om
		}
	}

	var wq wire.Question
	if err := json.Unmarshal(qBytes, &wq); err != nil {
		return PackQuestion{}, err
	}
	if critOrder != nil {
		switch wq.Type {
		case "choice":
			wq.ChoiceCriteria = critOrder
		case "span":
			wq.SpanCriteria = critOrder
		}
	}
	return PackQuestion{
		Question: wq,
		When:     when,
		Stage:    stage,
	}, nil
}

type rawTOMLQuestion struct {
	Type          string   `toml:"type"`
	Instructions  any      `toml:"instructions"`
	Criteria      any      `toml:"criteria"`
	MinConfidence *float64 `toml:"min_confidence"`
	When          string   `toml:"when"`
	Stage         int      `toml:"stage"`
}

type rawTOMLPackDoc struct {
	SchemaVersion string                     `toml:"schema_version"`
	Name          string                     `toml:"name"`
	Version       string                     `toml:"version"`
	Description   string                     `toml:"description"`
	Model         string                     `toml:"model"`
	EscalateTo    string                     `toml:"escalate_to"`
	Stage2Model   string                     `toml:"stage2_model"`
	MinConfidence *float64                   `toml:"min_confidence"`
	PassIf        string                     `toml:"pass_if"`
	SHA256        string                     `toml:"sha256"`
	Questions     map[string]rawTOMLQuestion `toml:"questions"`
}

func parseTOMLPack(data []byte) (*Pack, error) {
	var raw rawTOMLPackDoc
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return nil, err
	}
	for _, u := range md.Undecoded() {
		if len(u) > 3 && u[0] == "questions" && (u[2] == "criteria" || u[2] == "instructions") {
			continue
		}
		return nil, fmt.Errorf("unknown field %q", u.String())
	}

	// Reconstruct question and criteria declaration order from TOML metadata.
	var qOrder []string
	seenQ := make(map[string]bool)
	critOrder := make(map[string][]string)
	seenCrit := make(map[string]map[string]bool)

	for _, key := range md.Keys() {
		if len(key) < 2 || key[0] != "questions" {
			continue
		}
		qid := key[1]
		if !seenQ[qid] {
			seenQ[qid] = true
			qOrder = append(qOrder, qid)
			seenCrit[qid] = make(map[string]bool)
		}
		if len(key) >= 4 && key[2] == "criteria" {
			opt := key[3]
			if !seenCrit[qid][opt] {
				seenCrit[qid][opt] = true
				critOrder[qid] = append(critOrder[qid], opt)
			}
		}
	}
	// Fallback in case any question wasn't covered in metadata keys.
	var extraQs []string
	for qid := range raw.Questions {
		if !seenQ[qid] {
			extraQs = append(extraQs, qid)
		}
	}
	slices.Sort(extraQs)
	qOrder = append(qOrder, extraQs...)

	qs := wire.NewOrderedMap[PackQuestion]()
	for _, qid := range qOrder {
		rq, ok := raw.Questions[qid]
		if !ok {
			continue
		}
		pq, err := convertTOMLQuestion(qid, rq, critOrder[qid])
		if err != nil {
			return nil, fmt.Errorf("question %q: %w", qid, err)
		}
		qs.Set(qid, pq)
	}

	return &Pack{
		SchemaVersion: raw.SchemaVersion,
		Name:          raw.Name,
		Version:       raw.Version,
		Description:   raw.Description,
		Model:         raw.Model,
		EscalateTo:    raw.EscalateTo,
		Stage2Model:   raw.Stage2Model,
		MinConfidence: raw.MinConfidence,
		PassIf:        raw.PassIf,
		Questions:     qs,
	}, nil
}

func convertTOMLQuestion(_ string, rq rawTOMLQuestion, optOrder []string) (PackQuestion, error) {
	kind := strings.ToLower(strings.TrimSpace(rq.Type))
	if kind == "" {
		return PackQuestion{}, errors.New("question.type is required")
	}
	if kind == "roundhouse.span" {
		kind = "span"
	}
	if rq.Instructions == nil {
		return PackQuestion{}, errors.New("question.instructions is required")
	}
	wq := wire.Question{
		Type:          kind,
		Instructions:  rq.Instructions,
		MinConfidence: rq.MinConfidence,
	}

	switch kind {
	case "noul":
		if rq.Criteria != nil {
			m, ok := rq.Criteria.(map[string]any)
			if !ok {
				return PackQuestion{}, errors.New("noul criteria must be a table with true/false keys")
			}
			for k := range m {
				if k != "true" && k != "false" {
					return PackQuestion{}, fmt.Errorf("noul criteria key %q invalid; only 'true' and 'false' are allowed", k)
				}
			}
			wq.NoulCriteria = &wire.NoulCriteria{True: m["true"], False: m["false"]}
		}
	case "choice", "span":
		m, ok := rq.Criteria.(map[string]any)
		if !ok {
			return PackQuestion{}, fmt.Errorf("%s question requires criteria table mapping option -> description", kind)
		}
		om := toOrderedCriteria(m, optOrder)
		if kind == "choice" {
			wq.ChoiceCriteria = om
		} else {
			wq.SpanCriteria = om
		}
	case "score":
		rawSlice, ok := rq.Criteria.([]any)
		if !ok {
			return PackQuestion{}, errors.New("score question requires criteria array of ordered level strings")
		}
		levels := make([]string, 0, len(rawSlice))
		for idx, item := range rawSlice {
			s, ok := item.(string)
			if !ok {
				return PackQuestion{}, fmt.Errorf("score criteria[%d] must be a string, got %T", idx, item)
			}
			levels = append(levels, s)
		}
		wq.ScoreCriteria = levels
	default:
		return PackQuestion{}, fmt.Errorf("unsupported question type %q", rq.Type)
	}

	return PackQuestion{
		Question: wq,
		When:     rq.When,
		Stage:    rq.Stage,
	}, nil
}

func toOrderedCriteria(m map[string]any, order []string) *wire.OrderedMap[any] {
	om := wire.NewOrderedMap[any]()
	seen := make(map[string]bool, len(m))
	for _, k := range order {
		if v, ok := m[k]; ok {
			om.Set(k, v)
			seen[k] = true
		}
	}
	var remaining []string
	for k := range m {
		if !seen[k] {
			remaining = append(remaining, k)
		}
	}
	slices.Sort(remaining)
	for _, k := range remaining {
		om.Set(k, m[k])
	}
	return om
}

func expandHomePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, trimmed[2:])
		}
	}
	return trimmed
}
