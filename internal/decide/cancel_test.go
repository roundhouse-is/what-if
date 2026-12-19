package decide

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/roundhouse-is/what-if/internal/config"
	"github.com/roundhouse-is/what-if/internal/wire"
)

const cancelTestGuard = 2 * time.Second

func TestDecideBatchAbortsOnContextCancelBeforeEscalation(t *testing.T) {
	t.Run("cancel_during_stage1_skips_escalation", func(t *testing.T) {
		unblock := make(chan struct{})
		fastDone := make(chan struct{}, 1)
		blockedEntered := make(chan struct{}, 1)
		var escCalls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string         `json:"model"`
				State map[string]any `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)

			if req.Model == "clef-accurate" {
				escCalls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"answers": map[string]any{
						"q1": map[string]any{"type": "noul", "noul": 0.95},
					},
				})
				return
			}

			item, _ := req.State["item"].(string)
			if item == "fast-uncertain" {
				// Borderline confidence triggers escalation unless batch aborts on ctx cancel.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"answers": map[string]any{
						"q1": map[string]any{"type": "noul", "noul": 0.54},
					},
				})
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				fastDone <- struct{}{}
				return
			}

			blockedEntered <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-unblock:
			}
		}))
		defer srv.Close()
		defer close(unblock)

		cfg := config.Default()
		cfg.BaseURL = srv.URL
		cfg.Wire = "systemone"
		cfg.MinConfidence = 0.70
		cfg.MaxParallel = 4
		cfg.Tiers["fast"] = config.TierConfig{Model: "clef-fast", EscalateTo: "accurate"}
		cfg.Tiers["accurate"] = config.TierConfig{Model: "clef-accurate"}
		svc := NewService(cfg)

		qs := wire.NewOrderedMap[wire.Question]()
		qs.Set("q1", wire.Question{Type: "noul", Instructions: "Valid?"})

		items := wire.NewOrderedMap[any]()
		items.Set("i1", "fast-uncertain")
		items.Set("i2", "slow-blocked")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		type batchOut struct {
			res *BatchDecideResult
			err error
		}
		done := make(chan batchOut, 1)
		go func() {
			_, batch, err := svc.Decide(ctx, DecideRequest{
				Items:     items,
				Questions: qs,
			})
			done <- batchOut{res: batch, err: err}
		}()

		for range 2 {
			select {
			case <-fastDone:
			case <-blockedEntered:
			case <-time.After(cancelTestGuard):
				t.Fatal("timed out waiting for stage 1 items to reach expected states")
			}
		}

		cancel()

		var out batchOut
		select {
		case out = <-done:
		case <-time.After(cancelTestGuard):
			t.Fatal("timed out waiting for Decide batch to return after cancel")
		}

		if !errors.Is(out.err, context.Canceled) {
			var n int
			if out.res != nil && out.res.Results != nil {
				n = out.res.Results.Len()
			}
			t.Fatalf("expected context.Canceled, got err=%v (results=%d)", out.err, n)
		}
		if got := escCalls.Load(); got != 0 {
			t.Fatalf("expected 0 escalation calls after cancel, got %d", got)
		}
	})

	t.Run("cancel_during_escalation_returns_canceled", func(t *testing.T) {
		unblock := make(chan struct{})
		escFastDone := make(chan struct{}, 1)
		escBlockedEntered := make(chan struct{}, 1)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string         `json:"model"`
				State map[string]any `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			item, _ := req.State["item"].(string)

			if req.Model == "clef-fast" {
				// Both items return uncertain on fast tier so both escalate.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"answers": map[string]any{
						"q1": map[string]any{"type": "noul", "noul": 0.52},
					},
				})
				return
			}

			if item == "esc-fast" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"answers": map[string]any{
						"q1": map[string]any{"type": "noul", "noul": 0.94},
					},
				})
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				escFastDone <- struct{}{}
				return
			}

			escBlockedEntered <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-unblock:
			}
		}))
		defer srv.Close()
		defer close(unblock)

		cfg := config.Default()
		cfg.BaseURL = srv.URL
		cfg.Wire = "systemone"
		cfg.MinConfidence = 0.70
		cfg.MaxParallel = 4
		cfg.Tiers["fast"] = config.TierConfig{Model: "clef-fast", EscalateTo: "accurate"}
		cfg.Tiers["accurate"] = config.TierConfig{Model: "clef-accurate"}
		svc := NewService(cfg)

		qs := wire.NewOrderedMap[wire.Question]()
		qs.Set("q1", wire.Question{Type: "noul", Instructions: "Valid?"})

		items := wire.NewOrderedMap[any]()
		items.Set("i1", "esc-fast")
		items.Set("i2", "esc-slow")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		type batchOut struct {
			res *BatchDecideResult
			err error
		}
		done := make(chan batchOut, 1)
		go func() {
			_, batch, err := svc.Decide(ctx, DecideRequest{
				Items:     items,
				Questions: qs,
			})
			done <- batchOut{res: batch, err: err}
		}()

		for range 2 {
			select {
			case <-escFastDone:
			case <-escBlockedEntered:
			case <-time.After(cancelTestGuard):
				t.Fatal("timed out waiting for escalation requests")
			}
		}

		cancel()

		var out batchOut
		select {
		case out = <-done:
		case <-time.After(cancelTestGuard):
			t.Fatal("timed out waiting for Decide batch to return after escalation cancel")
		}

		if !errors.Is(out.err, context.Canceled) {
			var n int
			if out.res != nil && out.res.Results != nil {
				n = out.res.Results.Len()
			}
			t.Fatalf("expected context.Canceled after escalation cancel, got err=%v (results=%d)", out.err, n)
		}
	})
}

func TestDecideBatchFunnelAbortsOnContextCancel(t *testing.T) {
	packTOML := `
schema_version = "1"
name = "funnel-cancel"
version = "1.0"
model = "fast"
stage2_model = "accurate"
pass_if = "needs_deep == false || deep == false"

[questions.needs_deep]
type = "noul"
stage = 1
instructions = "Requires deep inspection?"

[questions.deep]
type = "noul"
stage = 2
when = "needs_deep == true"
instructions = "Deep violation found?"
`

	t.Run("cancel_during_stage1_skips_stage2", func(t *testing.T) {
		unblock := make(chan struct{})
		fastDone := make(chan struct{}, 1)
		blockedEntered := make(chan struct{}, 1)
		var s2Calls atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string         `json:"model"`
				State map[string]any `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)

			if req.Model == "stage2-m" {
				s2Calls.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"answers": map[string]any{
						"deep": map[string]any{"type": "noul", "noul": 0.10},
					},
				})
				return
			}

			item, _ := req.State["item"].(string)
			if item == "hot-fast" {
				// Passing stage-1 gate (needs_deep=true) would enter stage 2 if not aborted.
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"answers": map[string]any{
						"needs_deep": map[string]any{"type": "noul", "noul": 0.92},
					},
				})
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				fastDone <- struct{}{}
				return
			}

			blockedEntered <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-unblock:
			}
		}))
		defer srv.Close()
		defer close(unblock)

		packDir := t.TempDir()
		mustWritePackFile(t, packDir, "funnel-cancel.toml", packTOML)

		cfg := config.Default()
		cfg.BaseURL = srv.URL
		cfg.Wire = "systemone"
		cfg.MinConfidence = 0.70
		cfg.MaxParallel = 4
		cfg.PackDirs = []string{packDir}
		cfg.Tiers["fast"] = config.TierConfig{Model: "stage1-m"}
		cfg.Tiers["accurate"] = config.TierConfig{Model: "stage2-m"}

		svc := NewService(cfg)
		if err := svc.InitPacks(); err != nil {
			t.Fatal(err)
		}

		items := wire.NewOrderedMap[any]()
		items.Set("i1", "hot-fast")
		items.Set("i2", "slow-blocked")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		type batchOut struct {
			res *BatchDecideResult
			err error
		}
		done := make(chan batchOut, 1)
		go func() {
			_, batch, err := svc.Decide(ctx, DecideRequest{
				Pack:  "funnel-cancel",
				Items: items,
			})
			done <- batchOut{res: batch, err: err}
		}()

		for range 2 {
			select {
			case <-fastDone:
			case <-blockedEntered:
			case <-time.After(cancelTestGuard):
				t.Fatal("timed out waiting for funnel stage 1 items")
			}
		}

		cancel()

		var out batchOut
		select {
		case out = <-done:
		case <-time.After(cancelTestGuard):
			t.Fatal("timed out waiting for funnel Decide to return after cancel")
		}

		if !errors.Is(out.err, context.Canceled) {
			var n int
			if out.res != nil && out.res.Results != nil {
				n = out.res.Results.Len()
			}
			t.Fatalf("expected context.Canceled, got err=%v (results=%d)", out.err, n)
		}
		if got := s2Calls.Load(); got != 0 {
			t.Fatalf("expected 0 stage 2 calls after cancel, got %d", got)
		}
	})

	t.Run("cancel_during_stage2_returns_canceled", func(t *testing.T) {
		unblock := make(chan struct{})
		s2FastDone := make(chan struct{}, 1)
		s2BlockedEntered := make(chan struct{}, 1)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string         `json:"model"`
				State map[string]any `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			item, _ := req.State["item"].(string)

			if req.Model == "stage1-m" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"answers": map[string]any{
						"needs_deep": map[string]any{"type": "noul", "noul": 0.92},
					},
				})
				return
			}

			if item == "s2-fast" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": req.Model,
					"answers": map[string]any{
						"deep": map[string]any{"type": "noul", "noul": 0.08},
					},
				})
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				s2FastDone <- struct{}{}
				return
			}

			s2BlockedEntered <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-unblock:
			}
		}))
		defer srv.Close()
		defer close(unblock)

		packDir := t.TempDir()
		mustWritePackFile(t, packDir, "funnel-cancel.toml", packTOML)

		cfg := config.Default()
		cfg.BaseURL = srv.URL
		cfg.Wire = "systemone"
		cfg.MinConfidence = 0.70
		cfg.MaxParallel = 4
		cfg.PackDirs = []string{packDir}
		cfg.Tiers["fast"] = config.TierConfig{Model: "stage1-m"}
		cfg.Tiers["accurate"] = config.TierConfig{Model: "stage2-m"}

		svc := NewService(cfg)
		if err := svc.InitPacks(); err != nil {
			t.Fatal(err)
		}

		items := wire.NewOrderedMap[any]()
		items.Set("i1", "s2-fast")
		items.Set("i2", "s2-slow")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		type batchOut struct {
			res *BatchDecideResult
			err error
		}
		done := make(chan batchOut, 1)
		go func() {
			_, batch, err := svc.Decide(ctx, DecideRequest{
				Pack:  "funnel-cancel",
				Items: items,
			})
			done <- batchOut{res: batch, err: err}
		}()

		for range 2 {
			select {
			case <-s2FastDone:
			case <-s2BlockedEntered:
			case <-time.After(cancelTestGuard):
				t.Fatal("timed out waiting for funnel stage 2 items")
			}
		}

		cancel()

		var out batchOut
		select {
		case out = <-done:
		case <-time.After(cancelTestGuard):
			t.Fatal("timed out waiting for funnel Decide to return after stage 2 cancel")
		}

		if !errors.Is(out.err, context.Canceled) {
			var n int
			if out.res != nil && out.res.Results != nil {
				n = out.res.Results.Len()
			}
			t.Fatalf("expected context.Canceled after stage 2 cancel, got err=%v (results=%d)", out.err, n)
		}
	})
}

func TestWhatIfCancelsSiblingsAndReturnsRootError(t *testing.T) {
	unblock := make(chan struct{})
	siblingsEntered := make(chan struct{}, 2)
	siblingCanceled := make(chan string, 2)
	const sentinel = "sentinel-whatif-boom"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State map[string]any `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mode, _ := req.State["mode"].(string)

		if mode == "boom" {
			// Wait until both baseline and slow sibling are in-flight before failing.
			for range 2 {
				select {
				case <-siblingsEntered:
				case <-r.Context().Done():
					return
				case <-unblock:
					return
				}
			}
			http.Error(w, sentinel, http.StatusInternalServerError)
			return
		}

		siblingsEntered <- struct{}{}
		select {
		case <-r.Context().Done():
			siblingCanceled <- mode
		case <-unblock:
		}
	}))
	defer srv.Close()
	defer close(unblock)

	cfg := config.Default()
	cfg.BaseURL = srv.URL
	cfg.Wire = "systemone"
	cfg.MaxParallel = 4
	cfg.Tiers["fast"] = config.TierConfig{Model: "clef-fast"}
	svc := NewService(cfg)

	qs := wire.NewOrderedMap[wire.Question]()
	qs.Set("risk", wire.Question{Type: "noul", Instructions: "Risky?"})

	scenarios := wire.NewOrderedMap[ScenarioInput]()
	scenarios.Set("slow", ScenarioInput{HasPatch: true, Patch: map[string]any{"mode": "slow"}})
	scenarios.Set("boom", ScenarioInput{HasPatch: true, Patch: map[string]any{"mode": "boom"}})

	done := make(chan error, 1)
	go func() {
		_, err := svc.WhatIf(context.Background(), WhatIfRequest{
			BaseState:    map[string]any{"mode": "base"},
			HasBaseState: true,
			Scenarios:    scenarios,
			Questions:    qs,
		})
		done <- err
	}()

	var canceledModes []string
	for range 2 {
		select {
		case m := <-siblingCanceled:
			canceledModes = append(canceledModes, m)
		case <-time.After(cancelTestGuard):
			t.Fatalf("siblings did not observe cancellation promptly; got %v", canceledModes)
		}
	}

	var err error
	select {
	case err = <-done:
	case <-time.After(cancelTestGuard):
		t.Fatal("WhatIf did not return promptly after sibling cancellation")
	}

	if err == nil {
		t.Fatal("expected error from WhatIf, got nil")
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("expected root error, not context.Canceled: %v", err)
	}
	if !strings.Contains(err.Error(), sentinel) {
		t.Fatalf("expected error to contain %q, got: %v", sentinel, err)
	}
}

func TestQuorumUnanimousCancelsSiblingsOnFirstError(t *testing.T) {
	runCase := func(t *testing.T, failModel string) {
		t.Helper()
		unblock := make(chan struct{})
		siblingsEntered := make(chan struct{}, 2)
		siblingCanceled := make(chan string, 2)
		const sentinel = "sentinel-quorum-unanimous-boom"

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)

			if req.Model == failModel {
				for range 2 {
					select {
					case <-siblingsEntered:
					case <-r.Context().Done():
						return
					case <-unblock:
						return
					}
				}
				http.Error(w, sentinel, http.StatusInternalServerError)
				return
			}

			siblingsEntered <- struct{}{}
			select {
			case <-r.Context().Done():
				siblingCanceled <- req.Model
			case <-unblock:
			}
		}))
		defer srv.Close()
		defer close(unblock)

		cfg := config.Default()
		cfg.BaseURL = srv.URL
		cfg.Wire = "systemone"
		cfg.MaxParallel = 4
		cfg.Tiers["fast"] = config.TierConfig{Model: "model-0"}
		cfg.Tiers["accurate"] = config.TierConfig{Model: "model-1"}
		cfg.Tiers["omni"] = config.TierConfig{Model: "model-2"}
		cfg.Quorums["strict"] = config.QuorumConfig{
			Members:      []string{"fast", "accurate", "omni"},
			MinAgreement: "unanimous",
		}
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
		svc := NewService(cfg)

		qs := wire.NewOrderedMap[wire.Question]()
		qs.Set("q1", wire.Question{Type: "noul", Instructions: "Safe?"})

		done := make(chan error, 1)
		go func() {
			_, _, err := svc.Decide(context.Background(), DecideRequest{
				State:     "payload",
				HasState:  true,
				Questions: qs,
				Model:     "quorum:strict",
			})
			done <- err
		}()

		var canceled []string
		for range 2 {
			select {
			case m := <-siblingCanceled:
				canceled = append(canceled, m)
			case <-time.After(cancelTestGuard):
				t.Fatalf("quorum siblings did not observe cancellation promptly; got %v", canceled)
			}
		}

		var err error
		select {
		case err = <-done:
		case <-time.After(cancelTestGuard):
			t.Fatal("quorum Decide did not return promptly after cancellation")
		}

		if err == nil {
			t.Fatal("expected error from unanimous quorum, got nil")
		}
		if errors.Is(err, context.Canceled) {
			t.Fatalf("expected root error, not context.Canceled: %v", err)
		}
		if !strings.Contains(err.Error(), sentinel) {
			t.Fatalf("expected error to contain %q, got: %v", sentinel, err)
		}
	}

	t.Run("member0_fails", func(t *testing.T) {
		runCase(t, "model-0")
	})

	t.Run("member2_fails_not_masked_by_earlier_canceled_siblings", func(t *testing.T) {
		runCase(t, "model-2")
	})
}

func TestQuorumMajorityToleratesSingleFailureButCancelsWhenImpossible(t *testing.T) {
	t.Run("tolerates_single_failure", func(t *testing.T) {
		unblock := make(chan struct{})
		m0Failed := make(chan struct{})
		var m0Once atomic.Bool
		var siblingSawCancel atomic.Bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)

			if req.Model == "model-0" {
				http.Error(w, "transient-single-member-failure", http.StatusInternalServerError)
				if m0Once.CompareAndSwap(false, true) {
					close(m0Failed)
				}
				return
			}

			select {
			case <-m0Failed:
			case <-r.Context().Done():
				siblingSawCancel.Store(true)
				return
			case <-unblock:
				return
			}

			if r.Context().Err() != nil {
				siblingSawCancel.Store(true)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": req.Model,
				"answers": map[string]any{
					"q1": map[string]any{"type": "noul", "noul": 0.90},
				},
			})
		}))
		defer srv.Close()
		defer close(unblock)

		cfg := config.Default()
		cfg.BaseURL = srv.URL
		cfg.Wire = "systemone"
		cfg.MinConfidence = 0.50
		cfg.MaxParallel = 4
		cfg.Tiers["fast"] = config.TierConfig{Model: "model-0"}
		cfg.Tiers["accurate"] = config.TierConfig{Model: "model-1"}
		cfg.Tiers["omni"] = config.TierConfig{Model: "model-2"}
		cfg.Quorums["maj"] = config.QuorumConfig{
			Members:      []string{"fast", "accurate", "omni"},
			MinAgreement: "majority",
		}
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
		svc := NewService(cfg)

		qs := wire.NewOrderedMap[wire.Question]()
		qs.Set("q1", wire.Question{Type: "noul", Instructions: "Safe?"})

		res, _, err := svc.Decide(context.Background(), DecideRequest{
			State:     "payload",
			HasState:  true,
			Questions: qs,
			Model:     "quorum:maj",
		})
		if err != nil {
			t.Fatalf("expected majority quorum to succeed with 2/3 members, got err: %v", err)
		}
		if siblingSawCancel.Load() {
			t.Fatal("majority quorum canceled sibling on single tolerable failure")
		}
		if !slices.Contains(res.Meta.Warnings, "quorum_partial_failure") {
			t.Fatalf("expected quorum_partial_failure warning, got %v", res.Meta.Warnings)
		}
		ans, ok := res.Answers.Get("q1")
		if !ok || ans.Uncertain || ans.Noul == nil || *ans.Noul < 0.85 {
			t.Fatalf("unexpected pooled answer after single member failure: %+v", ans)
		}
	})

	t.Run("cancels_remaining_sibling_when_majority_impossible", func(t *testing.T) {
		unblock := make(chan struct{})
		m0Entered := make(chan struct{})
		var m0EnteredOnce atomic.Bool
		m0Canceled := make(chan struct{}, 1)
		const sentinel = "sentinel-quorum-majority-boom"

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)

			if req.Model == "model-0" {
				if m0EnteredOnce.CompareAndSwap(false, true) {
					close(m0Entered)
				}
				select {
				case <-r.Context().Done():
					m0Canceled <- struct{}{}
				case <-unblock:
				}
				return
			}

			select {
			case <-m0Entered:
			case <-r.Context().Done():
				return
			case <-unblock:
				return
			}
			http.Error(w, sentinel, http.StatusInternalServerError)
		}))
		defer srv.Close()
		defer close(unblock)

		cfg := config.Default()
		cfg.BaseURL = srv.URL
		cfg.Wire = "systemone"
		cfg.MaxParallel = 4
		cfg.Tiers["fast"] = config.TierConfig{Model: "model-0"}
		cfg.Tiers["accurate"] = config.TierConfig{Model: "model-1"}
		cfg.Tiers["omni"] = config.TierConfig{Model: "model-2"}
		cfg.Quorums["maj"] = config.QuorumConfig{
			Members:      []string{"fast", "accurate", "omni"},
			MinAgreement: "majority",
		}
		if err := cfg.Validate(); err != nil {
			t.Fatal(err)
		}
		svc := NewService(cfg)

		qs := wire.NewOrderedMap[wire.Question]()
		qs.Set("q1", wire.Question{Type: "noul", Instructions: "Safe?"})

		done := make(chan error, 1)
		go func() {
			_, _, err := svc.Decide(context.Background(), DecideRequest{
				State:     "payload",
				HasState:  true,
				Questions: qs,
				Model:     "quorum:maj",
			})
			done <- err
		}()

		select {
		case <-m0Canceled:
		case <-time.After(cancelTestGuard):
			t.Fatal("remaining sibling did not observe cancellation when majority became impossible")
		}

		var err error
		select {
		case err = <-done:
		case <-time.After(cancelTestGuard):
			t.Fatal("majority quorum Decide did not return promptly after becoming impossible")
		}

		if err == nil {
			t.Fatal("expected error when 2/3 majority quorum members failed, got nil")
		}
		if errors.Is(err, context.Canceled) {
			t.Fatalf("expected root error, not context.Canceled: %v", err)
		}
		if !strings.Contains(err.Error(), sentinel) {
			t.Fatalf("expected error to contain %q, got: %v", sentinel, err)
		}
	})
}
