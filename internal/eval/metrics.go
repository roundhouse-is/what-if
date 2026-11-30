package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/roundhouse-is/what-if/internal/decide"
	"github.com/roundhouse-is/what-if/internal/wire"
)

const logLossEps = 1e-12

// Sample represents one scored (or refused) question evaluation from a golden dataset case.
type Sample struct {
	CaseID     string
	QuestionID string
	Type       string
	PHat       float64
	Conf       *float64
	Correct    bool
	Brier      float64
	LogLoss    float64
	Refused    bool
}

// CalibrationBin holds reliability diagram statistics for one probability bin.
type CalibrationBin struct {
	Lower         float64 `json:"lower"`
	Upper         float64 `json:"upper"`
	Count         int     `json:"count"`
	AvgConfidence float64 `json:"avg_confidence"`
	Accuracy      float64 `json:"accuracy"`
	Gap           float64 `json:"gap"`
}

// ThresholdPoint holds selective prediction metrics at one min_confidence cutoff.
type ThresholdPoint struct {
	Threshold         float64  `json:"threshold"`
	Answered          int      `json:"answered"`
	Abstained         int      `json:"abstained"`
	Coverage          float64  `json:"coverage"`
	SelectiveAccuracy *float64 `json:"selective_accuracy"`
	Risk              *float64 `json:"risk"`
}

// Metrics summarizes calibration, proper scoring rules, and selective prediction curves.
type Metrics struct {
	Total                    int              `json:"total"`
	Scored                   int              `json:"scored"`
	Refused                  int              `json:"refused"`
	Accuracy                 float64          `json:"accuracy"`
	Brier                    float64          `json:"brier"`
	LogLoss                  float64          `json:"log_loss"`
	ECE                      float64          `json:"ece"`
	ACE                      float64          `json:"ace"`
	AURC                     float64          `json:"aurc"`
	RecommendedMinConfidence *float64         `json:"recommended_min_confidence,omitempty"`
	Bins                     []CalibrationBin `json:"bins"`
	Curve                    []ThresholdPoint `json:"curve"`
}

// ValidateExpected checks that expected matches the schema of q before issuing upstream calls.
func ValidateExpected(qid string, q wire.Question, expected any) error {
	switch q.Type {
	case "noul":
		if _, ok := expected.(bool); !ok {
			return fmt.Errorf("question %q (noul) expected boolean label, got %T", qid, expected)
		}
		return nil
	case "choice":
		s, ok := expected.(string)
		if !ok {
			return fmt.Errorf("question %q (choice) expected string label, got %T", qid, expected)
		}
		if q.ChoiceCriteria == nil {
			return fmt.Errorf("question %q (choice) has no criteria options", qid)
		}
		if _, exists := q.ChoiceCriteria.Get(s); !exists {
			return fmt.Errorf("question %q expected choice %q not found in criteria", qid, s)
		}
		return nil
	case "score":
		_, err := resolveScoreIndex(qid, q.ScoreCriteria, expected)
		return err
	case "span":
		return fmt.Errorf("what-if eval supports noul, choice, and score questions; got span (%q)", qid)
	default:
		return fmt.Errorf("question %q has unsupported type %q", qid, q.Type)
	}
}

func resolveScoreIndex(qid string, levels []string, expected any) (int, error) {
	if len(levels) == 0 {
		return 0, fmt.Errorf("question %q (score) has no criteria levels", qid)
	}
	switch v := expected.(type) {
	case string:
		for i, lbl := range levels {
			if lbl == v {
				return i, nil
			}
		}
		return 0, fmt.Errorf("question %q expected score label %q not in criteria %v", qid, v, levels)
	case json.Number:
		idx, err := v.Int64()
		if err != nil {
			f, ferr := v.Float64()
			if ferr != nil || f != math.Trunc(f) {
				return 0, fmt.Errorf("question %q (score) expected integer index or level string, got %s", qid, v.String())
			}
			idx = int64(f)
		}
		if idx < 0 || int(idx) >= len(levels) {
			return 0, fmt.Errorf("question %q expected score index %d out of range [0, %d)", qid, idx, len(levels))
		}
		return int(idx), nil
	case int:
		if v < 0 || v >= len(levels) {
			return 0, fmt.Errorf("question %q expected score index %d out of range [0, %d)", qid, v, len(levels))
		}
		return v, nil
	case int64:
		if v < 0 || int(v) >= len(levels) {
			return 0, fmt.Errorf("question %q expected score index %d out of range [0, %d)", qid, v, len(levels))
		}
		return int(v), nil
	case float64:
		if v != math.Trunc(v) {
			return 0, fmt.Errorf("question %q (score) expected integer index or level string, got %g", qid, v)
		}
		idx := int(v)
		if idx < 0 || idx >= len(levels) {
			return 0, fmt.Errorf("question %q expected score index %d out of range [0, %d)", qid, idx, len(levels))
		}
		return idx, nil
	default:
		return 0, fmt.Errorf("question %q (score) expected string label or integer index, got %T", qid, expected)
	}
}

// ExtractSample computes calibration and proper scoring values for one answered question.
func ExtractSample(caseID, qid string, q wire.Question, ans decide.EnrichedAnswer, expected any) (Sample, error) {
	if err := ValidateExpected(qid, q, expected); err != nil {
		return Sample{}, fmt.Errorf("case %q: %w", caseID, err)
	}

	s := Sample{
		CaseID:     caseID,
		QuestionID: qid,
		Type:       q.Type,
		Conf:       cloneFloatPtr(ans.Confidence),
	}
	if ans.Refused {
		s.Refused = true
		return s, nil
	}

	switch q.Type {
	case "noul":
		if ans.Noul == nil {
			return Sample{}, fmt.Errorf("case %q question %q missing noul probability", caseID, qid)
		}
		p := clamp01(*ans.Noul)
		expBool := expected.(bool)
		predBool := p >= 0.5
		s.Correct = predBool == expBool
		s.PHat = math.Max(p, 1-p)
		yNum := 0.0
		pTrue := 1 - p
		if expBool {
			yNum = 1.0
			pTrue = p
		}
		s.Brier = (p - yNum) * (p - yNum)
		s.LogLoss = -math.Log(math.Max(pTrue, logLossEps))
		if s.Conf == nil {
			c := math.Abs(2*p - 1)
			s.Conf = &c
		}
		return s, nil

	case "choice":
		expOpt := expected.(string)
		pred := ans.Choice
		probs, hasProbs := choiceProbMap(q.ChoiceCriteria, ans.Probabilities)
		if pred == "" && hasProbs {
			pred = argmaxChoice(q.ChoiceCriteria, probs)
		}
		if pred == "" {
			return Sample{}, fmt.Errorf("case %q question %q missing choice prediction", caseID, qid)
		}
		s.Correct = pred == expOpt
		if hasProbs {
			var brier float64
			for _, opt := range q.ChoiceCriteria.Entries {
				p := clamp01(probs[opt.Key])
				target := 0.0
				if opt.Key == expOpt {
					target = 1.0
				}
				diff := p - target
				brier += diff * diff
			}
			s.Brier = brier
			s.LogLoss = -math.Log(math.Max(clamp01(probs[expOpt]), logLossEps))
			s.PHat = clamp01(probs[pred])
		} else {
			pHat := 1.0
			if ans.Confidence != nil {
				pHat = clamp01(*ans.Confidence)
			}
			s.PHat = pHat
			if s.Correct {
				s.Brier = (1 - pHat) * (1 - pHat)
				s.LogLoss = -math.Log(math.Max(pHat, logLossEps))
			} else {
				s.Brier = 1.0
				s.LogLoss = -math.Log(logLossEps)
			}
		}
		if s.Conf == nil {
			c := s.PHat
			s.Conf = &c
		}
		return s, nil

	case "score":
		yIdx, _ := resolveScoreIndex(qid, q.ScoreCriteria, expected)
		probs, hasProbs := scoreProbSlice(q.ScoreCriteria, ans.Probabilities)
		if hasProbs {
			predIdx := 0
			bestP := -1.0
			var brier float64
			for l, p := range probs {
				p = clamp01(p)
				if p > bestP {
					bestP = p
					predIdx = l
				}
				target := 0.0
				if l == yIdx {
					target = 1.0
				}
				diff := p - target
				brier += diff * diff
			}
			s.Correct = predIdx == yIdx
			s.PHat = clamp01(bestP)
			s.Brier = brier
			s.LogLoss = -math.Log(math.Max(clamp01(probs[yIdx]), logLossEps))
		} else if ans.Score != nil {
			predIdx := int(math.Round(*ans.Score))
			if predIdx < 0 {
				predIdx = 0
			} else if predIdx >= len(q.ScoreCriteria) {
				predIdx = len(q.ScoreCriteria) - 1
			}
			s.Correct = predIdx == yIdx
			pHat := 1.0
			if ans.Confidence != nil {
				pHat = clamp01(*ans.Confidence)
			}
			s.PHat = pHat
			if s.Correct {
				s.Brier = (1 - pHat) * (1 - pHat)
				s.LogLoss = -math.Log(math.Max(pHat, logLossEps))
			} else {
				s.Brier = 1.0
				s.LogLoss = -math.Log(logLossEps)
			}
		} else {
			return Sample{}, fmt.Errorf("case %q question %q missing score probability distribution and score value", caseID, qid)
		}
		if s.Conf == nil {
			c := s.PHat
			s.Conf = &c
		}
		return s, nil

	default:
		return Sample{}, fmt.Errorf("case %q question %q unsupported type %q", caseID, qid, q.Type)
	}
}

func choiceProbMap(criteria *wire.OrderedMap[any], probs *wire.OrderedMap[float64]) (map[string]float64, bool) {
	if criteria == nil || probs == nil || probs.Len() == 0 {
		return nil, false
	}
	out := make(map[string]float64, criteria.Len())
	foundAny := false
	for _, opt := range criteria.Entries {
		if p, ok := probs.Get(opt.Key); ok {
			out[opt.Key] = p
			foundAny = true
		}
	}
	return out, foundAny
}

func argmaxChoice(criteria *wire.OrderedMap[any], probs map[string]float64) string {
	bestKey := ""
	bestP := -1.0
	for _, opt := range criteria.Entries {
		if p, ok := probs[opt.Key]; ok && p > bestP {
			bestP = p
			bestKey = opt.Key
		}
	}
	return bestKey
}

func scoreProbSlice(levels []string, probs *wire.OrderedMap[float64]) ([]float64, bool) {
	if len(levels) == 0 || probs == nil || probs.Len() == 0 {
		return nil, false
	}
	out := make([]float64, len(levels))
	foundAny := false
	for idx, lbl := range levels {
		if p, ok := probs.Get(strconv.Itoa(idx)); ok {
			out[idx] = p
			foundAny = true
			continue
		}
		if p, ok := probs.Get(lbl); ok {
			out[idx] = p
			foundAny = true
		}
	}
	return out, foundAny
}

// ComputeMetrics calculates ECE, ACE, Brier, LogLoss, AURC, selective accuracy curves,
// and recommended min_confidence from samples.
func ComputeMetrics(samples []Sample, thresholds []float64, bins int, targetAccuracy float64) Metrics {
	if bins < 1 {
		bins = 10
	}
	out := Metrics{
		Total: len(samples),
		Bins:  make([]CalibrationBin, bins),
	}
	for b := 0; b < bins; b++ {
		out.Bins[b] = CalibrationBin{
			Lower: float64(b) / float64(bins),
			Upper: float64(b+1) / float64(bins),
		}
	}

	scored := make([]Sample, 0, len(samples))
	binConfSum := make([]float64, bins)
	binAccSum := make([]float64, bins)
	var accSum, brierSum, logLossSum float64

	for _, s := range samples {
		if s.Refused {
			out.Refused++
			continue
		}
		scored = append(scored, s)
		if s.Correct {
			accSum += 1.0
		}
		brierSum += s.Brier
		logLossSum += s.LogLoss

		pHat := clamp01(s.PHat)
		idx := min(max(int(pHat*float64(bins)), 0), bins-1)
		out.Bins[idx].Count++
		binConfSum[idx] += pHat
		if s.Correct {
			binAccSum[idx] += 1.0
		}
	}

	out.Scored = len(scored)
	if out.Scored > 0 {
		n := float64(out.Scored)
		out.Accuracy = round6(accSum / n)
		out.Brier = round6(brierSum / n)
		out.LogLoss = round6(logLossSum / n)

		var ece float64
		for b := 0; b < bins; b++ {
			cnt := out.Bins[b].Count
			if cnt == 0 {
				continue
			}
			avgConf := binConfSum[b] / float64(cnt)
			acc := binAccSum[b] / float64(cnt)
			gap := math.Abs(acc - avgConf)
			out.Bins[b].AvgConfidence = round6(avgConf)
			out.Bins[b].Accuracy = round6(acc)
			out.Bins[b].Gap = round6(gap)
			ece += (float64(cnt) / n) * gap
		}
		out.ECE = round6(ece)
		out.ACE = round6(computeACE(scored, bins))
		out.AURC = round6(computeAURC(scored))
	}

	cleanThresholds := normalizeThresholds(thresholds)
	out.Curve = make([]ThresholdPoint, 0, len(cleanThresholds))
	for _, tau := range cleanThresholds {
		pt := evaluateThreshold(samples, tau)
		out.Curve = append(out.Curve, pt)
		if out.RecommendedMinConfidence == nil &&
			pt.SelectiveAccuracy != nil &&
			*pt.SelectiveAccuracy >= targetAccuracy &&
			pt.Coverage > 0 {
			rec := tau
			out.RecommendedMinConfidence = &rec
		}
	}

	return out
}

func computeACE(scored []Sample, bins int) float64 {
	n := len(scored)
	if n == 0 {
		return 0
	}
	ordered := make([]Sample, n)
	copy(ordered, scored)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].PHat != ordered[j].PHat {
			return ordered[i].PHat < ordered[j].PHat
		}
		if ordered[i].CaseID != ordered[j].CaseID {
			return ordered[i].CaseID < ordered[j].CaseID
		}
		return ordered[i].QuestionID < ordered[j].QuestionID
	})

	var ace float64
	for b := 0; b < bins; b++ {
		start := b * n / bins
		end := (b + 1) * n / bins
		if end <= start {
			continue
		}
		cnt := end - start
		var confSum, accSum float64
		for _, s := range ordered[start:end] {
			confSum += clamp01(s.PHat)
			if s.Correct {
				accSum += 1.0
			}
		}
		avgConf := confSum / float64(cnt)
		acc := accSum / float64(cnt)
		ace += (float64(cnt) / float64(n)) * math.Abs(acc-avgConf)
	}
	return ace
}

func computeAURC(scored []Sample) float64 {
	n := len(scored)
	if n == 0 {
		return 0
	}
	type item struct {
		conf    float64
		correct bool
	}
	items := make([]item, n)
	for i, s := range scored {
		c := clamp01(s.PHat)
		if s.Conf != nil {
			c = clamp01(*s.Conf)
		}
		items[i] = item{conf: c, correct: s.Correct}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].conf > items[j].conf
	})

	var prevCov, prevRisk float64
	var aurc float64
	var cumAnswered, cumErrors int
	firstGroup := true

	for i := 0; i < n; {
		groupConf := items[i].conf
		for i < n && items[i].conf == groupConf {
			cumAnswered++
			if !items[i].correct {
				cumErrors++
			}
			i++
		}
		cov := float64(cumAnswered) / float64(n)
		risk := float64(cumErrors) / float64(cumAnswered)
		if firstGroup {
			prevCov = 0
			prevRisk = risk
			firstGroup = false
		}
		aurc += (cov - prevCov) * (prevRisk + risk) / 2.0
		prevCov = cov
		prevRisk = risk
	}
	return aurc
}

func evaluateThreshold(samples []Sample, tau float64) ThresholdPoint {
	total := len(samples)
	if total == 0 {
		return ThresholdPoint{Threshold: tau}
	}
	var answered, abstained, correct int
	for _, s := range samples {
		if sampleAbstains(s, tau) {
			abstained++
			continue
		}
		answered++
		if s.Correct {
			correct++
		}
	}
	cov := round6(float64(answered) / float64(total))
	pt := ThresholdPoint{
		Threshold: tau,
		Answered:  answered,
		Abstained: abstained,
		Coverage:  cov,
	}
	if answered > 0 {
		acc := round6(float64(correct) / float64(answered))
		risk := round6(1.0 - acc)
		pt.SelectiveAccuracy = &acc
		pt.Risk = &risk
	}
	return pt
}

func sampleAbstains(s Sample, tau float64) bool {
	if s.Refused {
		return true
	}
	if tau <= 0 || s.Conf == nil {
		return false
	}
	return *s.Conf < tau
}

func normalizeThresholds(raw []float64) []float64 {
	if len(raw) == 0 {
		return []float64{0.0, 0.5, 0.6, 0.7, 0.75, 0.8, 0.85, 0.9, 0.95}
	}
	sorted := make([]float64, len(raw))
	copy(sorted, raw)
	sort.Float64s(sorted)
	out := make([]float64, 0, len(sorted))
	for _, v := range sorted {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func round6(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}

func cloneFloatPtr(src *float64) *float64 {
	if src == nil {
		return nil
	}
	v := *src
	return &v
}
