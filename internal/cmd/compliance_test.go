package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KLIXPERT-io/text-cli/internal/aigateway"
	"github.com/KLIXPERT-io/text-cli/internal/compliance"
	"github.com/KLIXPERT-io/text-cli/internal/config"
	"github.com/KLIXPERT-io/text-cli/internal/errs"
	"github.com/KLIXPERT-io/text-cli/internal/input"
	"github.com/KLIXPERT-io/text-cli/internal/output"
	"github.com/spf13/cobra"
)

const crSample = "Unsere Faltenbehandlung wirkt garantiert und ist völlig ohne Nebenwirkungen. " +
	"Dr. Müller ist ein erfahrener Arzt. Termine nach Vereinbarung."

// crRun runs `text compliance` with only the persistent flags it reads, on a
// config the test controls, and never the developer's config file or cache.
func crRun(t *testing.T, cfg *config.Config, args ...string) (string, error) {
	t.Helper()
	t.Setenv("TEXT_LANG", "")
	if cfg == nil {
		cfg = config.Default()
	}
	st := &State{Cfg: cfg}
	root := &cobra.Command{Use: "text", SilenceUsage: true, SilenceErrors: true}
	pf := root.PersistentFlags()
	pf.StringVar(&st.OutputFormat, "output", "json", "output format")
	pf.StringVar(&st.Lang, "lang", "", "analysis language")
	pf.StringArrayVarP(&st.Files, "file", "f", nil, "read text from a file")
	pf.StringVar(&st.InputFormat, "input-format", "text", "input format")
	pf.StringVar(&st.TextField, "text-field", "text", "JSONL text field")
	pf.StringVar(&st.IDField, "id-field", "id", "JSONL id field")
	pf.Int64Var(&st.MaxBytes, "max-bytes", input.DefaultMaxBytes, "max input size")
	root.AddCommand(newComplianceCmd())

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"compliance"}, args...))
	root.SetContext(context.WithValue(context.Background(), stateKey, st))
	err := root.Execute()
	return out.String(), err
}

type crEnvelope struct {
	Data struct {
		Policy      string               `json:"policy"`
		Model       string               `json:"model"`
		Findings    []compliance.Finding `json:"findings"`
		Risks       map[string]int       `json:"risks"`
		HighestRisk string               `json:"highest_risk"`
		Total       int                  `json:"total"`
	} `json:"data"`
	Meta output.Meta `json:"meta"`
}

func crDecode(t *testing.T, out string) crEnvelope {
	t.Helper()
	var env crEnvelope
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("output is not the JSON envelope: %v\n%s", err, out)
	}
	return env
}

func TestComplianceOfflineReportsThePatternLayer(t *testing.T) {
	out, err := crRun(t, nil, "--offline", crSample)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	env := crDecode(t, out)
	if env.Data.Policy != "hwg" || env.Data.Model != "" {
		t.Errorf("policy %q model %q, want hwg and no model under --offline", env.Data.Policy, env.Data.Model)
	}
	if env.Data.Total != 2 || env.Data.HighestRisk != "high" {
		t.Fatalf("total %d highest %q, want the guarantee and the side-effect claim, highest high: %+v", env.Data.Total, env.Data.HighestRisk, env.Data.Findings)
	}
	for _, f := range env.Data.Findings {
		if f.Excerpt != crSample[f.Start:f.End] {
			t.Errorf("%s: excerpt %q is not text[%d:%d]", f.Check, f.Excerpt, f.Start, f.End)
		}
	}
	if env.Meta.APICalls != 0 || env.Meta.Provider != "" || env.Meta.Language != "de" {
		t.Errorf("meta = %+v, want no calls, no provider, language de", env.Meta)
	}
}

func TestComplianceFlagsAndGates(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantTotal int
		wantCode  errs.Code // empty: success
	}{
		{name: "--min-risk high keeps only the high finding", args: []string{"--offline", "--min-risk", "high", crSample}, wantTotal: 1},
		{name: "--fail-on high fails after printing", args: []string{"--offline", "--fail-on", "high", crSample}, wantTotal: 2, wantCode: errs.CodeGeneric},
		{name: "--fail-on ignores what --min-risk filtered out", args: []string{"--offline", "--min-risk", "high", "--fail-on", "medium", "Die Behandlung ist schmerzfrei."}, wantTotal: 0},
		{name: "a clean text passes the gate", args: []string{"--offline", "--fail-on", "low", "Unsere Praxis liegt zentral. Termine nach Vereinbarung."}, wantTotal: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := crRun(t, nil, tc.args...)
			if tc.wantCode == "" && err != nil {
				t.Fatalf("run: %v", err)
			}
			if tc.wantCode != "" {
				var e *errs.E
				if !errors.As(err, &e) || e.Code != tc.wantCode {
					t.Fatalf("err = %v, want %s", err, tc.wantCode)
				}
			}
			if env := crDecode(t, out); env.Data.Total != tc.wantTotal {
				t.Errorf("total = %d, want %d", env.Data.Total, tc.wantTotal)
			}
		})
	}
}

func TestComplianceRefusesWhatItCannotCheck(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode errs.Code
		wantHint string
	}{
		{name: "English copy is not checked with German patterns", args: []string{"--offline", "This treatment is guaranteed to work and has no side effects at all."}, wantCode: errs.CodeUnsupportedLanguage, wantHint: "--lang de"},
		{name: "an unknown policy names the known ones", args: []string{"--offline", "--policy", "uwg", crSample}, wantCode: errs.CodeInvalidArgs, wantHint: "hwg"},
		{name: "an unknown risk", args: []string{"--offline", "--min-risk", "severe", crSample}, wantCode: errs.CodeInvalidArgs, wantHint: "low"},
		{name: "no key points at the key and at --offline", args: []string{crSample}, wantCode: errs.CodeAuthMissing, wantHint: "--offline"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(aigateway.EnvAPIKey, "")
			_, err := crRun(t, nil, tc.args...)
			var e *errs.E
			if !errors.As(err, &e) || e.Code != tc.wantCode {
				t.Fatalf("err = %v, want %s", err, tc.wantCode)
			}
			if !strings.Contains(e.Hint, tc.wantHint) {
				t.Errorf("hint %q does not mention %q", e.Hint, tc.wantHint)
			}
		})
	}
}

// The whole model path: key from the environment, base URL from the config,
// a decision per sentence, and the answer merged into the output.
func TestComplianceAsksTheModelThroughTheGateway(t *testing.T) {
	// Atomic: the command asks about several sentences at once.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req aigateway.DecideRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.Header.Get("Authorization") != "Bearer vck_test" || req.Model != "typesafe-ai/jev-1.14.0" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, sentence, _ := strings.Cut(req.Input, "SENTENCE:\n")
		answers := make([]aigateway.Answer, len(req.Questions))
		for i, q := range req.Questions {
			p := 0.03
			if q.Name == "hwg_3_3b" && strings.Contains(sentence, "erfahrener Arzt") {
				p = 0.7
			}
			answers[i] = aigateway.Answer{Type: aigateway.QuestionPredicate, Name: q.Name, Probability: &p}
		}
		_ = json.NewEncoder(w).Encode(aigateway.DecideResponse{Model: req.Model, Answers: answers})
	}))
	defer srv.Close()

	t.Setenv(aigateway.EnvAPIKey, "vck_test")
	cfg := config.Default()
	cfg.AIGateway.BaseURL = srv.URL
	cfg.Compliance.Model = "typesafe-ai/jev-1.14.0"

	out, err := crRun(t, cfg, crSample)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	env := crDecode(t, out)
	if calls.Load() != 4 || env.Meta.APICalls != 4 || env.Meta.Provider != "ai-gateway" {
		t.Errorf("calls %d, meta %+v; want 3 sentences + 1 document through ai-gateway", calls.Load(), env.Meta)
	}
	if env.Data.Model != "typesafe-ai/jev-1.14.0" {
		t.Errorf("model = %q, want the configured one", env.Data.Model)
	}
	var sawModel, sawDowngrade bool
	for _, f := range env.Data.Findings {
		switch {
		case f.Source == compliance.SourceModel && f.Check == "hwg-3-3b":
			sawModel = f.Excerpt == "Dr. Müller ist ein erfahrener Arzt."
		case f.Source == compliance.SourcePattern && f.Risk == compliance.RiskLow:
			sawDowngrade = true
		}
	}
	if !sawModel {
		t.Errorf("no model finding spanning the credential sentence: %+v", env.Data.Findings)
	}
	if !sawDowngrade {
		t.Errorf("the pattern hits the model answered no to were not downgraded: %+v", env.Data.Findings)
	}
}
