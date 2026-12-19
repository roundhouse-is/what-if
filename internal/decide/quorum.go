package decide

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/wire"
)

func (s *Service) decideQuorumSingle(
	ctx context.Context,
	quorumName string,
	qc config.QuorumConfig,
	ask wire.Ask,
	reqMinConf *float64,
	escalateOpt *bool,
) (DecideResult, error) {
	if escalateOpt != nil && *escalateOpt {
		return DecideResult{}, fmt.Errorf("escalate=true is not supported with quorum target %q", config.QuorumPrefix+quorumName)
	}
	k := len(qc.Members)
	if k < 2 {
		return DecideResult{}, fmt.Errorf("quorum %q requires at least 2 members, got %d", quorumName, k)
	}

	callerKey := UpstreamAPIKeyFromContext(ctx)
	targets := make([]config.ResolvedTarget, k)
	defaultMinConf := s.Cfg.MinConfidence
	for i, member := range qc.Members {
		t, err := s.Cfg.ResolveQuorumMember(member)
		if err != nil {
			return DecideResult{}, fmt.Errorf("quorum %q: %w", quorumName, err)
		}
		if callerKey != "" && t.BaseURL == s.Cfg.BaseURL {
			t.APIKey = callerKey
		}
		if t.MinConfidence > defaultMinConf {
			defaultMinConf = t.MinConfidence
		}
		targets[i] = t
	}
	if reqMinConf != nil {
		defaultMinConf = *reqMinConf
	}

	started := time.Now()
	maxPar := min(s.Cfg.MaxParallel, k)
	if maxPar < 1 {
		maxPar = 1
	}
	sem := make(chan struct{}, maxPar)

	agreementMode := strings.ToLower(strings.TrimSpace(qc.MinAgreement))
	if agreementMode == "" {
		agreementMode = config.DefaultQuorumMinAgreement
	}
	requiredVotes := requiredAgreementVotes(k, agreementMode)

	fanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	memberReplies := make([]wire.Reply, k)
	memberErrs := make([]error, k)
	var failedCount atomic.Int32
	var wg sync.WaitGroup
	for i := range k {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-fanCtx.Done():
				memberErrs[idx] = fanCtx.Err()
				return
			}

			memberAsk := ask
			memberAsk.Model = targets[idx].Model
			reply, err := s.Wire.Decide(fanCtx, targets[idx], memberAsk)
			if err != nil {
				memberErrs[idx] = err
				if agreementMode == "unanimous" || k-int(failedCount.Add(1)) < requiredVotes {
					cancel()
				}
				return
			}
			memberReplies[idx] = reply
		}(i)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return DecideResult{}, err
	}

	succeeding := 0
	for i := range k {
		if memberErrs[i] == nil {
			succeeding++
		}
	}
	firstRootMemberErr := func() (int, error) {
		fallbackIdx := -1
		for i := range k {
			if memberErrs[i] == nil {
				continue
			}
			if !errors.Is(memberErrs[i], context.Canceled) {
				return i, memberErrs[i]
			}
			if fallbackIdx < 0 {
				fallbackIdx = i
			}
		}
		if fallbackIdx >= 0 {
			return fallbackIdx, memberErrs[fallbackIdx]
		}
		return -1, nil
	}
	if agreementMode == "unanimous" && succeeding < k {
		if idx, err := firstRootMemberErr(); err != nil {
			return DecideResult{}, fmt.Errorf(
				"quorum %q failed closed on member %q: %s",
				quorumName,
				qc.Members[idx],
				s.Cfg.SanitizeErrorWith(err, callerKey),
			)
		}
	}
	if succeeding < requiredVotes {
		if idx, err := firstRootMemberErr(); err != nil {
			return DecideResult{}, fmt.Errorf(
				"quorum %q failed (%d/%d members succeeded, required %d); first error from %q: %s",
				quorumName,
				succeeding,
				k,
				requiredVotes,
				qc.Members[idx],
				s.Cfg.SanitizeErrorWith(err, callerKey),
			)
		}
		return DecideResult{}, fmt.Errorf("quorum %q failed (%d/%d members succeeded, required %d)", quorumName, succeeding, k, requiredVotes)
	}

	votes := make([]wire.QuorumVote, 0, k)
	var okReplies []wire.Reply
	var warnings []string
	if succeeding < k {
		warnings = appendUniqueString(warnings, "quorum_partial_failure")
	}

	var totalUsage wire.Usage
	allCalibrated := true
	allCacheHit := true
	for i := range k {
		if memberErrs[i] != nil {
			votes = append(votes, wire.QuorumVote{
				Member: qc.Members[i],
				Model:  targets[i].Model,
				Tier:   targets[i].Tier,
				Wire:   targets[i].Wire,
				Error:  s.Cfg.SanitizeErrorWith(memberErrs[i], callerKey),
			})
			continue
		}
		r := memberReplies[i]
		okReplies = append(okReplies, r)
		if !r.Meta.Calibrated {
			allCalibrated = false
		}
		if !r.Meta.CacheHit {
			allCacheHit = false
		}
		totalUsage.InputTokens += r.Usage.InputTokens
		totalUsage.OutputTokens += r.Usage.OutputTokens
		totalUsage.TotalTokens += r.Usage.TotalTokens
		for _, w := range r.Meta.Warnings {
			warnings = appendUniqueString(warnings, w)
		}
		votes = append(votes, wire.QuorumVote{
			Member:     qc.Members[i],
			Model:      firstNonEmptyString(r.Model, targets[i].Model),
			Tier:       targets[i].Tier,
			Wire:       r.Meta.Wire,
			Calibrated: r.Meta.Calibrated,
			LatencyMS:  r.Meta.LatencyMS,
			Answers:    extractQuorumVoteAnswers(r.Answers),
		})
	}

	uncalGuard := qc.EffectiveRequireCalibrated() && !allCalibrated
	if uncalGuard {
		warnings = appendUniqueString(warnings, "quorum_uncalibrated_member")
	}

	maxJSD := qc.EffectiveMaxJSD()
	pooledAnswers := wire.NewOrderedMap[EnrichedAnswer]()
	if ask.Questions != nil {
		for _, qEntry := range ask.Questions.Entries {
			threshold := defaultMinConf
			if qEntry.Value.MinConfidence != nil {
				threshold = *qEntry.Value.MinConfidence
			}
			ans := poolQuorumQuestion(qEntry.Key, qEntry.Value, okReplies, k, requiredVotes, maxJSD, threshold, uncalGuard)
			pooledAnswers.Set(qEntry.Key, ans)
		}
	}

	latency := round2MS(time.Since(started))
	return DecideResult{
		Model:      config.QuorumPrefix + quorumName,
		Tier:       "quorum",
		Calibrated: allCalibrated,
		Answers:    pooledAnswers,
		Usage:      totalUsage.Normalized(),
		Meta: wire.ReplyMeta{
			Wire:        "quorum",
			LatencyMS:   latency,
			Calibrated:  allCalibrated,
			CacheHit:    len(okReplies) > 0 && allCacheHit,
			Warnings:    warnings,
			Quorum:      quorumName,
			QuorumVotes: votes,
		},
	}, nil
}

func extractQuorumVoteAnswers(answers *wire.OrderedMap[wire.Answer]) *wire.OrderedMap[wire.QuorumVoteAnswer] {
	if answers == nil {
		return nil
	}
	out := wire.NewOrderedMap[wire.QuorumVoteAnswer]()
	for _, e := range answers.Entries {
		out.Set(e.Key, wire.QuorumVoteAnswer{
			Type:          e.Value.Type,
			Noul:          e.Value.Noul,
			Choice:        e.Value.Choice,
			Score:         e.Value.Score,
			Confidence:    e.Value.Confidence,
			Refused:       e.Value.Refused,
			Probabilities: e.Value.Probabilities,
		})
	}
	return out
}

func requiredAgreementVotes(k int, agreementMode string) int {
	if agreementMode == "majority" {
		return k/2 + 1
	}
	return k
}

func poolQuorumQuestion(
	qid string,
	q wire.Question,
	replies []wire.Reply,
	totalMembers int,
	requiredVotes int,
	maxJSD float64,
	threshold float64,
	uncalGuard bool,
) EnrichedAnswer {
	memberAns := make([]wire.Answer, 0, len(replies))
	missingAnswer := false
	for _, r := range replies {
		if r.Answers == nil {
			missingAnswer = true
			continue
		}
		a, ok := r.Answers.Get(qid)
		if !ok {
			missingAnswer = true
			continue
		}
		if a.Refused {
			return EnrichedAnswer{
				Type:          q.Type,
				Refused:       true,
				RefusalReason: a.RefusalReason,
				Uncertain:     true,
			}
		}
		memberAns = append(memberAns, a)
	}
	if len(memberAns) == 0 {
		return EnrichedAnswer{Type: q.Type, Uncertain: true}
	}

	var pooled EnrichedAnswer
	switch q.Type {
	case "noul":
		pooled = poolNoulQuorum(memberAns, totalMembers, requiredVotes, maxJSD, threshold, uncalGuard)
	case "choice":
		pooled = poolChoiceQuorum(q, memberAns, totalMembers, requiredVotes, maxJSD, threshold, uncalGuard)
	case "score":
		pooled = poolScoreQuorum(q, memberAns, totalMembers, requiredVotes, maxJSD, threshold, uncalGuard)
	case "span":
		pooled = poolSpanQuorum(memberAns, totalMembers, requiredVotes, maxJSD, threshold, uncalGuard)
	default:
		pooled = EnrichedAnswer{Type: q.Type, Uncertain: true}
	}
	if missingAnswer || uncalGuard {
		pooled.Uncertain = true
	}
	return pooled
}

func poolNoulQuorum(
	memberAns []wire.Answer,
	totalMembers int,
	requiredVotes int,
	maxJSD float64,
	threshold float64,
	uncalGuard bool,
) EnrichedAnswer {
	probs := make([]float64, 0, len(memberAns))
	dists := make([][]float64, 0, len(memberAns))
	missingProb := false
	for _, a := range memberAns {
		if a.Noul == nil {
			missingProb = true
			continue
		}
		p := clamp01(*a.Noul)
		probs = append(probs, p)
		dists = append(dists, []float64{p, 1 - p})
	}
	if len(probs) == 0 {
		return EnrichedAnswer{Type: "noul", Uncertain: true}
	}

	var sum float64
	for _, p := range probs {
		sum += p
	}
	pBar := sum / float64(len(probs))
	conf := math.Abs(2*pBar - 1)
	jsd := normalizedJSD(dists)

	targetPositive := pBar >= 0.5
	matchingVotes := 0
	for _, p := range probs {
		if targetPositive && p > 0.5 {
			matchingVotes++
		} else if !targetPositive && p < 0.5 {
			matchingVotes++
		}
	}
	agreeRatio := float64(matchingVotes) / float64(totalMembers)

	uncertain := uncalGuard ||
		missingProb ||
		pBar == 0.5 ||
		matchingVotes < requiredVotes ||
		jsd > maxJSD ||
		(threshold > 0 && conf < threshold)

	return EnrichedAnswer{
		Type:           "noul",
		Noul:           &pBar,
		Confidence:     &conf,
		Disagreement:   &jsd,
		AgreementRatio: &agreeRatio,
		Uncertain:      uncertain,
	}
}

func poolChoiceQuorum(
	q wire.Question,
	memberAns []wire.Answer,
	totalMembers int,
	requiredVotes int,
	maxJSD float64,
	threshold float64,
	uncalGuard bool,
) EnrichedAnswer {
	keys := collectChoiceKeys(q, memberAns)
	if len(keys) == 0 {
		return EnrichedAnswer{Type: "choice", Uncertain: true}
	}

	keyIndex := make(map[string]int, len(keys))
	for i, k := range keys {
		keyIndex[k] = i
	}

	dists := make([][]float64, 0, len(memberAns))
	picks := make([]string, 0, len(memberAns))
	for _, a := range memberAns {
		dist := make([]float64, len(keys))
		var distSum float64
		if a.Probabilities != nil && a.Probabilities.Len() > 0 {
			for _, e := range a.Probabilities.Entries {
				if idx, ok := keyIndex[e.Key]; ok && e.Value > 0 {
					dist[idx] = e.Value
					distSum += e.Value
				}
			}
		}
		switch {
		case distSum > 0:
			for i := range dist {
				dist[i] /= distSum
			}
		case a.Choice != "":
			if idx, ok := keyIndex[a.Choice]; ok {
				dist[idx] = 1
			}
		}
		pick := strings.TrimSpace(a.Choice)
		if pick == "" {
			pick = keys[argmaxIndex(dist)]
		}
		picks = append(picks, pick)
		dists = append(dists, dist)
	}

	pooledVec := meanDistribution(dists, len(keys))
	winnerIdx := argmaxIndex(pooledVec)
	winner := keys[winnerIdx]

	pooledProbs := wire.NewOrderedMap[float64]()
	for i, k := range keys {
		pooledProbs.Set(k, pooledVec[i])
	}

	p1, p2, n := topTwoProbs(pooledProbs)
	var top2Ptr *float64
	var confPtr *float64
	if n >= 2 {
		margin := p1 - p2
		top2Ptr = &margin
		c := (float64(n)*p1 - 1) / float64(n-1)
		if c < 0 {
			c = 0
		}
		confPtr = &c
	}

	matchingVotes := 0
	for _, pick := range picks {
		if pick == winner {
			matchingVotes++
		}
	}
	agreeRatio := float64(matchingVotes) / float64(totalMembers)
	jsd := normalizedJSD(dists)

	uncertain := uncalGuard ||
		matchingVotes < requiredVotes ||
		jsd > maxJSD ||
		(confPtr != nil && threshold > 0 && *confPtr < threshold)

	return EnrichedAnswer{
		Type:           "choice",
		Choice:         winner,
		Confidence:     confPtr,
		Top2Margin:     top2Ptr,
		Disagreement:   &jsd,
		AgreementRatio: &agreeRatio,
		Probabilities:  pooledProbs,
		Uncertain:      uncertain,
	}
}

func poolScoreQuorum(
	q wire.Question,
	memberAns []wire.Answer,
	totalMembers int,
	requiredVotes int,
	maxJSD float64,
	threshold float64,
	uncalGuard bool,
) EnrichedAnswer {
	levels := q.ScoreCriteria
	lCount := len(levels)
	if lCount < 2 {
		return EnrichedAnswer{Type: "score", Uncertain: true}
	}

	dists := make([][]float64, 0, len(memberAns))
	scores := make([]float64, 0, len(memberAns))
	confs := make([]float64, 0, len(memberAns))
	discreteVotes := make([]int, 0, len(memberAns))

	for _, a := range memberAns {
		dist, ok := extractScoreDistribution(levels, a)
		if !ok {
			return EnrichedAnswer{Type: "score", Uncertain: true}
		}
		dists = append(dists, dist)

		scalar := expectedScore(dist)
		if a.Score != nil {
			scalar = clampScore(*a.Score, lCount)
		}
		scores = append(scores, scalar)
		discreteVotes = append(discreteVotes, clampInt(int(math.Round(scalar)), 0, lCount-1))
		if a.Confidence != nil {
			confs = append(confs, *a.Confidence)
		}
	}

	var scoreSum float64
	for _, sc := range scores {
		scoreSum += sc
	}
	meanScore := scoreSum / float64(len(scores))
	winnerIdx := clampInt(int(math.Round(meanScore)), 0, lCount-1)

	pooledVec := meanDistribution(dists, lCount)
	pooledProbs := wire.NewOrderedMap[float64]()
	for i, lvl := range levels {
		pooledProbs.Set(lvl, pooledVec[i])
	}

	jsd := normalizedJSD(dists)
	conf := clamp01(1 - jsd)
	if len(confs) == len(memberAns) {
		var confSum float64
		for _, c := range confs {
			confSum += c
		}
		conf = confSum / float64(len(confs))
	}

	matchingVotes := 0
	for _, idx := range discreteVotes {
		if idx == winnerIdx {
			matchingVotes++
		}
	}
	agreeRatio := float64(matchingVotes) / float64(totalMembers)

	uncertain := uncalGuard ||
		matchingVotes < requiredVotes ||
		jsd > maxJSD ||
		(threshold > 0 && conf < threshold)

	return EnrichedAnswer{
		Type:           "score",
		Score:          &meanScore,
		Choice:         levels[winnerIdx],
		Confidence:     &conf,
		Disagreement:   &jsd,
		AgreementRatio: &agreeRatio,
		Probabilities:  pooledProbs,
		Uncertain:      uncertain,
	}
}

func poolSpanQuorum(
	memberAns []wire.Answer,
	totalMembers int,
	requiredVotes int,
	maxJSD float64,
	threshold float64,
	uncalGuard bool,
) EnrichedAnswer {
	type spanKey struct {
		label string
		start int64
		end   int64
		text  string
	}
	type spanAgg struct {
		rep      wire.Span
		scoreSum float64
		members  map[int]bool
	}

	agg := make(map[spanKey]*spanAgg)
	for mIdx, a := range memberAns {
		for _, sp := range a.Spans {
			k := spanKey{label: sp.Label, start: sp.Start, end: sp.End}
			if sp.Start == 0 && sp.End == 0 {
				k.text = sp.Text
			}
			entry := agg[k]
			if entry == nil {
				entry = &spanAgg{
					rep:     sp,
					members: make(map[int]bool),
				}
				agg[k] = entry
			}
			if !entry.members[mIdx] {
				entry.members[mIdx] = true
				entry.scoreSum += sp.Score
			}
		}
	}

	var consensus []wire.Span
	var minSpanScore float64
	hasMinScore := false
	for _, entry := range agg {
		votes := len(entry.members)
		if votes < requiredVotes {
			continue
		}
		sp := entry.rep
		sp.Score = entry.scoreSum / float64(votes)
		if !hasMinScore || sp.Score < minSpanScore {
			minSpanScore = sp.Score
			hasMinScore = true
		}
		consensus = append(consensus, sp)
	}
	sort.Slice(consensus, func(i, j int) bool {
		if consensus[i].Start != consensus[j].Start {
			return consensus[i].Start < consensus[j].Start
		}
		if consensus[i].End != consensus[j].End {
			return consensus[i].End < consensus[j].End
		}
		return consensus[i].Label < consensus[j].Label
	})

	var agreeRatio float64
	if len(agg) == 0 {
		agreeRatio = float64(len(memberAns)) / float64(totalMembers)
	} else {
		agreeRatio = float64(len(consensus)) / float64(len(agg))
	}
	disagreement := clamp01(1 - agreeRatio)
	conf := agreeRatio
	if hasMinScore {
		conf = minSpanScore
	}

	uncertain := uncalGuard ||
		len(memberAns) < requiredVotes ||
		disagreement > maxJSD ||
		(threshold > 0 && conf < threshold)

	return EnrichedAnswer{
		Type:           "span",
		Spans:          consensus,
		Confidence:     &conf,
		Disagreement:   &disagreement,
		AgreementRatio: &agreeRatio,
		Uncertain:      uncertain,
	}
}

func collectChoiceKeys(q wire.Question, memberAns []wire.Answer) []string {
	var keys []string
	seen := make(map[string]bool)
	addKey := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		keys = append(keys, k)
	}
	if q.ChoiceCriteria != nil {
		for _, e := range q.ChoiceCriteria.Entries {
			addKey(e.Key)
		}
	}
	for _, a := range memberAns {
		if a.Probabilities != nil {
			for _, e := range a.Probabilities.Entries {
				addKey(e.Key)
			}
		}
		addKey(a.Choice)
	}
	return keys
}

func extractScoreDistribution(levels []string, a wire.Answer) ([]float64, bool) {
	lCount := len(levels)
	dist := make([]float64, lCount)
	if a.Probabilities != nil && a.Probabilities.Len() > 0 {
		var sum float64
		for i, lvl := range levels {
			if p, ok := a.Probabilities.Get(lvl); ok && p > 0 {
				dist[i] = p
				sum += p
			}
		}
		if sum > 0 {
			for i := range dist {
				dist[i] /= sum
			}
			return dist, true
		}
	}
	if a.Score == nil {
		return nil, false
	}
	s := clampScore(*a.Score, lCount)
	lo := int(math.Floor(s))
	hi := int(math.Ceil(s))
	if lo == hi {
		dist[lo] = 1
		return dist, true
	}
	frac := s - float64(lo)
	dist[lo] = 1 - frac
	dist[hi] = frac
	return dist, true
}

func normalizedJSD(dists [][]float64) float64 {
	m := len(dists)
	if m < 2 {
		return 0
	}
	support := len(dists[0])
	if support == 0 {
		return 0
	}
	mean := meanDistribution(dists, support)
	var memberEntropySum float64
	for _, d := range dists {
		memberEntropySum += shannonEntropyBase2(d)
	}
	jsd := shannonEntropyBase2(mean) - memberEntropySum/float64(m)
	norm := jsd / math.Log2(float64(m))
	return clamp01(norm)
}

func meanDistribution(dists [][]float64, support int) []float64 {
	mean := make([]float64, support)
	if len(dists) == 0 {
		return mean
	}
	for _, d := range dists {
		for j := range support {
			if j < len(d) {
				mean[j] += d[j]
			}
		}
	}
	inv := 1.0 / float64(len(dists))
	for j := range mean {
		mean[j] *= inv
	}
	return mean
}

func shannonEntropyBase2(p []float64) float64 {
	var h float64
	for _, v := range p {
		if v > 0 {
			h -= v * math.Log2(v)
		}
	}
	return h
}

func argmaxIndex(vals []float64) int {
	bestIdx := 0
	for i := 1; i < len(vals); i++ {
		if vals[i] > vals[bestIdx] {
			bestIdx = i
		}
	}
	return bestIdx
}

func expectedScore(dist []float64) float64 {
	var sum float64
	for i, p := range dist {
		sum += float64(i) * p
	}
	return sum
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampScore(v float64, levels int) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	maxVal := float64(levels - 1)
	if v > maxVal {
		return maxVal
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (s *Service) quorumWidth(model string) int {
	_, qc, isQuorum, err := s.Cfg.ParseQuorumTarget(model)
	if err != nil || !isQuorum || len(qc.Members) < 1 {
		return 1
	}
	return len(qc.Members)
}

// QuorumView describes one configured quorum target for discovery APIs without exposing secrets.
type QuorumView struct {
	Name              string   `json:"name"`
	Target            string   `json:"target"`
	Members           []string `json:"members"`
	MinAgreement      string   `json:"min_agreement"`
	MaxJSD            float64  `json:"max_jsd"`
	RequireCalibrated bool     `json:"require_calibrated"`
}
