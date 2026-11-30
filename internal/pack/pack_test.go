package pack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func fptr(v float64) *float64 { return &v }

func TestParseTOMLAndJSONOrderAndYAMLTrapImmunity(t *testing.T) {
	tomlData := `
schema_version = "1"
name = "pr-readiness"
version = "1.2.0"
description = "Pre-merge safety and risk rubric"
model = "fast"
escalate_to = "accurate"
min_confidence = 0.75
pass_if = '!breaking_api && !(security_risk in ["high", "critical"]) && !security_risk.uncertain'

[questions.zebra_first]
type = "noul"
instructions = "First declared question starting with z."

[questions.breaking_api]
type = "noul"
instructions = "Does this diff break public API?"

[questions.migration_documented]
type = "noul"
when = "breaking_api"
instructions = "Does the diff document migration steps?"

[questions.security_risk]
type = "choice"
min_confidence = 0.85
instructions = "Classify security surface."
[questions.security_risk.criteria]
no = "No security impact"
low = "Internal helper"
high = "Auth or crypto change"
critical = "Credential exposure"
other = "Ambiguous"
`

	p, err := ParseBytes("pr-readiness.toml", []byte(tomlData), false)
	if err != nil {
		t.Fatalf("ParseBytes TOML failed: %v", err)
	}
	wantQs := []string{"zebra_first", "breaking_api", "migration_documented", "security_risk"}
	if got := p.Questions.Keys(); !slices.Equal(got, wantQs) {
		t.Fatalf("TOML question order lost: got %v want %v", got, wantQs)
	}
	secQ, _ := p.Questions.Get("security_risk")
	wantOpts := []string{"no", "low", "high", "critical", "other"}
	if got := secQ.Question.ChoiceCriteria.Keys(); !slices.Equal(got, wantOpts) {
		t.Fatalf("TOML choice criteria order/keys broken (YAML trap check for 'no'): got %v want %v", got, wantOpts)
	}
	if !strings.HasPrefix(p.SHA256, "sha256:") || len(p.SHA256) != len("sha256:")+64 {
		t.Fatalf("unexpected digest: %q", p.SHA256)
	}

	// JSON resource canonical round-trip produces identical digest and ordering.
	canon, err := p.CanonicalJSON()
	if err != nil {
		t.Fatalf("CanonicalJSON failed: %v", err)
	}
	p2, err := ParseBytes("pr-readiness.json", canon, false)
	if err != nil {
		t.Fatalf("ParseBytes CanonicalJSON failed: %v", err)
	}
	if p2.SHA256 != p.SHA256 || !slices.Equal(p2.Questions.Keys(), wantQs) {
		t.Fatalf("canonical JSON round-trip mismatch: p2.sha=%s p.sha=%s keys=%v", p2.SHA256, p.SHA256, p2.Questions.Keys())
	}
}

func TestParseJSONPackOrderAndDigestMatchTOML(t *testing.T) {
	tomlData := `
schema_version = "1"
name = "sample"
pass_if = "z_first && severity >= 1 && !tag.uncertain"

[questions.z_first]
type = "noul"
instructions = "Check z."

[questions.tag]
type = "choice"
instructions = "Pick tag."
[questions.tag.criteria]
no = "None"
yes = "Yes"
other = "Other"

[questions.severity]
type = "score"
instructions = "Rate severity."
criteria = ["low", "medium", "high"]
`
	jsonData := `{
  "schema_version": "1",
  "name": "sample",
  "pass_if": "z_first && severity >= 1 && !tag.uncertain",
  "questions": {
    "z_first": {
      "type": "noul",
      "instructions": "Check z."
    },
    "tag": {
      "type": "choice",
      "instructions": "Pick tag.",
      "criteria": {
        "no": "None",
        "yes": "Yes",
        "other": "Other"
      }
    },
    "severity": {
      "type": "score",
      "instructions": "Rate severity.",
      "criteria": ["low", "medium", "high"]
    }
  }
}`

	pTOML, err := ParseBytes("sample.toml", []byte(tomlData), false)
	if err != nil {
		t.Fatalf("ParseBytes TOML: %v", err)
	}
	pJSON, err := ParseBytes("sample.json", []byte(jsonData), false)
	if err != nil {
		t.Fatalf("ParseBytes JSON: %v", err)
	}
	if pTOML.SHA256 != pJSON.SHA256 {
		t.Fatalf("equivalent TOML and JSON packs produced differing digests: %s vs %s", pTOML.SHA256, pJSON.SHA256)
	}
	if !slices.Equal(pJSON.Questions.Keys(), []string{"z_first", "tag", "severity"}) {
		t.Fatalf("JSON question order not preserved: %v", pJSON.Questions.Keys())
	}
}

func TestKleeneExpressionTruthTableAndTypeChecks(t *testing.T) {
	qTypes := map[string]string{
		"a": "noul",
		"b": "noul",
		"c": "choice",
		"s": "score",
		"x": "span",
	}

	// Verify Strong Kleene truth table for a && b, a || b, !a, accessors, and comparisons.
	eAnd, err := CompileExpr("a && b", qTypes)
	if err != nil {
		t.Fatal(err)
	}
	eOr, err := CompileExpr("a || b", qTypes)
	if err != nil {
		t.Fatal(err)
	}
	eNot, err := CompileExpr("!a", qTypes)
	if err != nil {
		t.Fatal(err)
	}

	pTrue, pFalse := 0.90, 0.10
	// a = false, b = uncertain -> false && unknown == false (short-circuit!), !unknown == unknown.
	ans := map[string]AnswerView{
		"a": {Type: "noul", Noul: &pFalse, Uncertain: false},
		"b": {Type: "noul", Noul: &pTrue, Uncertain: true},
	}
	if got := eAnd.Eval(ans); got != TriFalse {
		t.Fatalf("false && uncertain expected TriFalse, got %v", got)
	}
	// Swapped order: unknown && false == false cleanly as well.
	ansSwapped := map[string]AnswerView{
		"a": {Type: "noul", Noul: &pTrue, Uncertain: true},
		"b": {Type: "noul", Noul: &pFalse, Uncertain: false},
	}
	if got := eAnd.Eval(ansSwapped); got != TriFalse {
		t.Fatalf("uncertain && false expected TriFalse, got %v", got)
	}
	// true && uncertain == uncertain.
	ans["a"] = AnswerView{Type: "noul", Noul: &pTrue, Uncertain: false}
	if got := eAnd.Eval(ans); got != TriUnknown {
		t.Fatalf("true && uncertain expected TriUnknown, got %v", got)
	}
	// true || uncertain == true.
	if got := eOr.Eval(ans); got != TriTrue {
		t.Fatalf("true || uncertain expected TriTrue, got %v", got)
	}
	// !uncertain == uncertain.
	if got := eNot.Eval(ansSwapped); got != TriUnknown {
		t.Fatalf("!uncertain expected TriUnknown, got %v", got)
	}

	// Accessors are always deterministic (even on uncertain/skipped questions).
	eAcc, err := CompileExpr(`a.uncertain && !a.skipped && a.confidence >= 0.1 && c.margin < 0.2 && a.p > 0.4`, qTypes)
	if err != nil {
		t.Fatalf("CompileExpr accessors: %v", err)
	}
	ansAcc := map[string]AnswerView{
		"a": {Type: "noul", Noul: fptr(0.55), Confidence: fptr(0.10), Uncertain: true},
		"c": {Type: "choice", Choice: "other", Top2Margin: fptr(0.05), Uncertain: true},
	}
	if got := eAcc.Eval(ansAcc); got != TriTrue {
		t.Fatalf("deterministic accessors expected TriTrue, got %v", got)
	}

	// Reject type mismatches, unknown IDs, bad accessors, and bare spans at compile time.
	badExprs := []string{
		`missing_q`,
		`a == "yes"`,
		`c < 1`,
		`c in [1, 2]`,
		`c.p > 0.5`,
		`x == "pii"`,
		`s + 1`,
		`!s`,
		`c in []`,
	}
	for _, expr := range badExprs {
		if _, err := CompileExpr(expr, qTypes); err == nil {
			t.Fatalf("expected CompileExpr error for invalid expression %q", expr)
		}
	}
}

func TestWhenMaskingStagesAndCycles(t *testing.T) {
	tomlData := `
schema_version = "1"
name = "funnel-pack"
pass_if = "gate && (deep_check || deep_check.skipped)"

[questions.gate]
type = "noul"
instructions = "Does item pass gate?"

[questions.followup]
type = "noul"
when = "gate"
instructions = "Follow-up inside stage 1?"

[questions.deep_check]
type = "noul"
stage = 2
when = "gate && followup"
instructions = "Deep stage-2 check?"
`
	p, err := ParseBytes("funnel.toml", []byte(tomlData), false)
	if err != nil {
		t.Fatalf("ParseBytes funnel: %v", err)
	}
	if !p.HasStage2() || p.Stage1Questions().Len() != 2 || p.Stage2Questions().Len() != 1 {
		t.Fatalf("unexpected stage split: s1=%d s2=%d", p.Stage1Questions().Len(), p.Stage2Questions().Len())
	}

	// When gate == false: followup and deep_check get masked to Skipped=true, Uncertain=false; pass_if fails cleanly on !gate.
	viewsFalse := map[string]AnswerView{
		"gate":       {Type: "noul", Noul: fptr(0.10)},
		"followup":   {Type: "noul", Noul: fptr(0.55), Uncertain: true},
		"deep_check": {Type: "noul", Noul: fptr(0.90)},
	}
	if NeedsStage2(p, viewsFalse) {
		t.Fatal("expected NeedsStage2 == false when gate is false")
	}
	masked := ApplyWhenMask(p, viewsFalse)
	if !viewsFalse["followup"].Skipped || viewsFalse["followup"].Uncertain {
		t.Fatalf("expected followup masked as skipped non-uncertain, got %+v", viewsFalse["followup"])
	}
	if !strings.HasPrefix(masked["followup"], "when_false:") {
		t.Fatalf("expected when_false reason, got %q", masked["followup"])
	}
	if got := EvaluatePassIf(p, viewsFalse); got != "fail" {
		t.Fatalf("expected verdict 'fail', got %q", got)
	}

	// Cycle detection & stage-1 referencing stage-2 rejection.
	cycleTOML := `
schema_version = "1"
name = "cycle"
[questions.a]
type = "noul"
when = "b"
instructions = "A?"
[questions.b]
type = "noul"
when = "a"
instructions = "B?"
`
	if _, err := ParseBytes("cycle.toml", []byte(cycleTOML), false); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got %v", err)
	}

	badStageTOML := `
schema_version = "1"
name = "bad-stage"
[questions.s1]
type = "noul"
when = "s2"
instructions = "S1?"
[questions.s2]
type = "noul"
stage = 2
when = "true"
instructions = "S2?"
`
	if _, err := ParseBytes("bad-stage.toml", []byte(badStageTOML), false); err == nil || !strings.Contains(err.Error(), "stage 1 question") {
		t.Fatalf("expected stage ordering error, got %v", err)
	}
}

func TestLoadDirsContainmentOverridesAndSizeCap(t *testing.T) {
	baseDir := t.TempDir()
	dirA := filepath.Join(baseDir, "a")
	dirB := filepath.Join(baseDir, "b")
	outside := filepath.Join(baseDir, "outside.toml")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	packV1 := `schema_version = "1"
name = "shared"
version = "1.0.0"
[questions.ok]
type = "noul"
instructions = "V1?"
`
	packV2 := `schema_version = "1"
name = "shared"
version = "2.0.0"
[questions.ok]
type = "noul"
instructions = "V2?"
`
	if err := os.WriteFile(filepath.Join(dirA, "shared.toml"), []byte(packV1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "shared.toml"), []byte(packV2), 0o600); err != nil {
		t.Fatal(err)
	}

	// Missing directory is skipped silently; later directory overrides earlier directory.
	reg, err := LoadDirs([]string{filepath.Join(baseDir, "does-not-exist"), dirA, dirB}, false)
	if err != nil {
		t.Fatalf("LoadDirs failed: %v", err)
	}
	got, ok := reg.Get("shared")
	if !ok || got.Version != "2.0.0" {
		t.Fatalf("expected override pack v2.0.0, got (%+v, %v)", got, ok)
	}

	// Symlink escaping dirA must fail inside os.Root containment.
	if err := os.WriteFile(outside, []byte(packV1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dirA, "escape.toml")); err == nil {
		if _, err := LoadDirs([]string{dirA}, false); err == nil {
			t.Fatal("expected symlink escape outside pack root to fail")
		}
		_ = os.Remove(filepath.Join(dirA, "escape.toml"))
	}

	// Oversized pack (> 256 KiB) must fail.
	huge := packV1 + "\ndescription = \"" + strings.Repeat("x", MaxPackBytes+10) + "\"\n"
	if err := os.WriteFile(filepath.Join(dirA, "huge.toml"), []byte(huge), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDirs([]string{dirA}, false); err == nil {
		t.Fatal("expected oversized pack > 256 KiB to fail")
	}

	// Exact 0.5 noul probability without Uncertain flag must evaluate to TriUnknown.
	halfExpr, err := CompileExpr("ok", map[string]string{"ok": "noul"})
	if err != nil {
		t.Fatal(err)
	}
	if got := halfExpr.Eval(map[string]AnswerView{"ok": {Type: "noul", Noul: fptr(0.5)}}); got != TriUnknown {
		t.Fatalf("expected noul=0.5 to evaluate to TriUnknown, got %v", got)
	}

	// Invalid escalate_to or stage-2 pack without stage-1 questions must fail compilation.
	badEsc := `schema_version = "1"
name = "bad-esc"
escalate_to = "custom-raw-model"
[questions.ok]
type = "noul"
instructions = "Ok?"
`
	if _, err := ParseBytes("bad-esc.toml", []byte(badEsc), false); err == nil {
		t.Fatal("expected non-tier escalate_to to fail compilation")
	}
	onlyStage2 := `schema_version = "1"
name = "only-s2"
[questions.ok]
type = "noul"
stage = 2
when = "ok.skipped == false"
instructions = "Ok?"
`
	if _, err := ParseBytes("only-s2.toml", []byte(onlyStage2), false); err == nil {
		t.Fatal("expected stage-2 pack without stage-1 questions to fail compilation")
	}
}
