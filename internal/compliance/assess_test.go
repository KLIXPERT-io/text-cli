package compliance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KLIXPERT-io/text-cli/internal/aigateway"
	"github.com/KLIXPERT-io/text-cli/internal/errs"
)

// fakeDecider answers by looking at the sentence under review: answer maps a
// substring of that sentence to the yes-probability of one check. Everything
// else is a confident no.
type fakeDecider struct {
	answer map[string]map[string]float64 // sentence substring -> check id -> p
	doc    map[string]float64            // document-scope check id -> p
	fail   []error                       // returned, in order, before answering

	mu    sync.Mutex
	calls int
}

func (f *fakeDecider) Model() string { return "fake/model" }

func (f *fakeDecider) Decide(_ context.Context, input string, qs []Question) (*Decision, error) {
	f.mu.Lock()
	f.calls++
	if len(f.fail) > 0 {
		err := f.fail[0]
		f.fail = f.fail[1:]
		f.mu.Unlock()
		return nil, err
	}
	f.mu.Unlock()

	dec := &Decision{Yes: map[string]float64{}, Cost: 0.001}
	_, sentence, isSentence := strings.Cut(input, "SENTENCE:\n")
	for _, q := range qs {
		id := strings.ReplaceAll(q.Name, "_", "-")
		dec.Yes[q.Name] = 0.02
		if !isSentence {
			if p, ok := f.doc[id]; ok {
				dec.Yes[q.Name] = p
			}
			continue
		}
		for sub, byCheck := range f.answer {
			if p, ok := byCheck[id]; ok && strings.Contains(sentence, sub) {
				dec.Yes[q.Name] = p
			}
		}
	}
	return dec, nil
}

type memCache struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (c *memCache) Get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok
}

func (c *memCache) Put(k string, v []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = v
}

type got struct {
	check, excerpt, source string
	risk                   Risk
}

func summarise(fs []Finding) []got {
	out := make([]got, len(fs))
	for i, f := range fs {
		out[i] = got{f.Check, f.Excerpt, f.Source, f.Risk}
	}
	return out
}

func TestAssessMergesThePatternsWithTheModel(t *testing.T) {
	tests := []struct {
		name string
		text string
		dec  *fakeDecider
		want []got
	}{
		{
			name: "a pattern the model agrees with is both, at the higher risk",
			text: "Die Behandlung wirkt garantiert.",
			dec:  &fakeDecider{answer: map[string]map[string]float64{"garantiert": {"hwg-3-2a": 0.95}}},
			want: []got{{"hwg-3-2a", "garantiert", SourceBoth, RiskHigh}},
		},
		{
			name: "a pattern the model rejects stays, at low risk",
			text: "Wir garantieren Ihnen einen Termin innerhalb einer Woche.",
			dec:  &fakeDecider{},
			want: []got{{"hwg-3-2a", "garantieren", SourcePattern, RiskLow}},
		},
		{
			name: "a claim no pattern names spans its sentence",
			text: "Unsere Praxis liegt in München. Nach der Kur sind Ihre Gelenke wieder wie neu.",
			dec:  &fakeDecider{answer: map[string]map[string]float64{"wie neu": {"hwg-3-1": 0.7}}},
			want: []got{{"hwg-3-1", "Nach der Kur sind Ihre Gelenke wieder wie neu.", SourceModel, RiskMedium}},
		},
		{
			name: "a document-scope answer is anchored at the document",
			text: "Unabhängige Informationen rund um gesunde Zähne. Die Praxis Dr. Weiß hilft Ihnen gern.",
			dec:  &fakeDecider{doc: map[string]float64{"hwg-3-2c": 0.9}},
			want: []got{{"hwg-3-2c", "Unabhängige Informationen", SourceBoth, RiskHigh}},
		},
		{
			name: "a document-scope yes without a pattern has no passage to point at",
			text: "Was Sie über Zahnersatz wissen sollten. Die Praxis Dr. Weiß hilft Ihnen gern.",
			dec:  &fakeDecider{doc: map[string]float64{"hwg-3-2c": 0.6}},
			want: []got{{"hwg-3-2c", "", SourceModel, RiskLow}},
		},
		{
			name: "a sentence the model is unsure about is not reported",
			text: "Viele Patienten fühlen sich danach besser.",
			dec:  &fakeDecider{answer: map[string]map[string]float64{"besser": {"hwg-3-1": 0.45}}},
			want: []got{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := Assess(context.Background(), analyze(t, tc.text), hwg(t), Options{Decider: tc.dec})
			if err != nil {
				t.Fatalf("Assess: %v", err)
			}
			g := summarise(rep.Findings)
			if len(g) != len(tc.want) {
				t.Fatalf("findings = %+v, want %+v", g, tc.want)
			}
			for i := range g {
				if g[i] != tc.want[i] {
					t.Errorf("finding %d = %+v, want %+v", i, g[i], tc.want[i])
				}
			}
			for _, f := range rep.Findings {
				if f.Probability == nil {
					t.Errorf("%s: no probability, but the model was asked", f.Check)
				}
			}
		})
	}
}

func TestAssessAsksOncePerSentenceAndOnceForTheDocument(t *testing.T) {
	text := "Erster Satz. Zweiter Satz. Dritter Satz."
	dec := &fakeDecider{}
	rep, err := Assess(context.Background(), analyze(t, text), hwg(t), Options{Decider: dec})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if dec.calls != 4 || rep.Calls != 4 {
		t.Errorf("calls = %d (reported %d), want 3 sentences + 1 document", dec.calls, rep.Calls)
	}
	if rep.SentencesAsked != 3 {
		t.Errorf("SentencesAsked = %d, want 3", rep.SentencesAsked)
	}
	if rep.Cost < 0.0039 || rep.Cost > 0.0041 {
		t.Errorf("Cost = %v, want the four calls summed", rep.Cost)
	}
}

func TestAssessServesARepeatRunFromCache(t *testing.T) {
	text := "Die Behandlung wirkt garantiert. Termine nach Vereinbarung."
	c := &memCache{m: map[string][]byte{}}
	dec := &fakeDecider{answer: map[string]map[string]float64{"garantiert": {"hwg-3-2a": 0.95}}}

	first, err := Assess(context.Background(), analyze(t, text), hwg(t), Options{Decider: dec, Cache: c})
	if err != nil {
		t.Fatalf("first Assess: %v", err)
	}
	callsAfterFirst := dec.calls

	second, err := Assess(context.Background(), analyze(t, text), hwg(t), Options{Decider: dec, Cache: c})
	if err != nil {
		t.Fatalf("second Assess: %v", err)
	}
	if dec.calls != callsAfterFirst {
		t.Errorf("the repeat run made %d calls, want 0", dec.calls-callsAfterFirst)
	}
	if second.Calls != 0 || second.CacheHits != first.Calls || second.Cost != 0 {
		t.Errorf("repeat run: calls %d, hits %d, cost %v; want 0, %d, 0", second.Calls, second.CacheHits, second.Cost, first.Calls)
	}
	if a, b := summarise(first.Findings), summarise(second.Findings); len(a) != len(b) || a[0] != b[0] {
		t.Errorf("cached findings %+v differ from fresh %+v", b, a)
	}

	// An edited sentence is a new question; the unchanged one is not.
	before := dec.calls
	if _, err := Assess(context.Background(), analyze(t, "Die Behandlung wirkt garantiert. Termine jederzeit."), hwg(t), Options{Decider: dec, Cache: c}); err != nil {
		t.Fatalf("third Assess: %v", err)
	}
	// Both sentences' excerpts include the neighbour, so both are new; the
	// document is new too.
	if got := dec.calls - before; got != 3 {
		t.Errorf("an edit cost %d calls, want 3 (two sentences whose excerpt changed, one document)", got)
	}
}

func TestAssessRetriesARetriableFailure(t *testing.T) {
	orig := sleep
	var slept []time.Duration
	sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	defer func() { sleep = orig }()

	dec := &fakeDecider{fail: []error{errs.New(errs.CodeRateLimited, "slow down").WithRetry(3)}}
	if _, err := Assess(context.Background(), analyze(t, "Ein Satz."), hwg(t), Options{Decider: dec, Concurrency: 1}); err != nil {
		t.Fatalf("Assess: %v, want the retry to recover", err)
	}
	if len(slept) != 1 || slept[0] != 3*time.Second {
		t.Errorf("slept %v, want one wait of the reported 3s", slept)
	}
}

func TestAssessFailsOnAnErrorThatIsNotRetriable(t *testing.T) {
	dec := &fakeDecider{fail: []error{errs.New(errs.CodeQuotaExceeded, "no balance")}}
	_, err := Assess(context.Background(), analyze(t, "Ein Satz. Noch ein Satz."), hwg(t), Options{Decider: dec, Concurrency: 1})
	var e *errs.E
	if !errors.As(err, &e) || e.Code != errs.CodeQuotaExceeded {
		t.Fatalf("err = %v, want quota_exceeded — a partial report must not read as a clean one", err)
	}
}

func TestAssessRefusesABookSentenceBySentence(t *testing.T) {
	text := strings.Repeat("Ein Satz. ", MaxSentences+1)
	_, err := Assess(context.Background(), analyze(t, text), hwg(t), Options{Decider: &fakeDecider{}})
	var e *errs.E
	if !errors.As(err, &e) || e.Code != errs.CodeInvalidArgs || !strings.Contains(e.Hint, "--offline") {
		t.Fatalf("err = %v, want invalid_args pointing at --offline", err)
	}
}

func TestAssessWithoutADeciderIsThePatternsAlone(t *testing.T) {
	rep, err := Assess(context.Background(), analyze(t, "Wirkt garantiert."), hwg(t), Options{})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if rep.Calls != 0 || len(rep.Findings) != 1 || rep.Findings[0].Source != SourcePattern {
		t.Fatalf("report = %+v, want one pattern finding and no calls", rep)
	}
}

func TestSentenceInputFramesTheSentenceWithItsNeighbours(t *testing.T) {
	d := analyze(t, "Erster Satz. Das wirkt garantiert. Dritter Satz.")
	tests := []struct {
		name string
		i    int
		want string
	}{
		{name: "the first sentence has no predecessor", i: 0, want: "EXCERPT:\nErster Satz. Das wirkt garantiert.\n\nSENTENCE:\nErster Satz."},
		{name: "a middle sentence sees both neighbours", i: 1, want: "EXCERPT:\nErster Satz. Das wirkt garantiert. Dritter Satz.\n\nSENTENCE:\nDas wirkt garantiert."},
		{name: "the last sentence has no successor", i: 2, want: "EXCERPT:\nDas wirkt garantiert. Dritter Satz.\n\nSENTENCE:\nDritter Satz."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sentenceInput(d, tc.i); got != tc.want {
				t.Fatalf("sentenceInput = %q, want %q", got, tc.want)
			}
		})
	}
}

// The gateway decider against a fake Decisions endpoint: names come back
// mapped, a refusal is counted and not read as "no", and an answer without a
// name is matched by position.
func TestGatewayDeciderMapsTheAnswers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"model":"typesafe-ai/jev","answers":[
			{"type":"predicate","name":"a","probability":0.8},
			{"type":"refusal","name":"b"},
			{"type":"predicate","probability":1.7}],
			"provider_metadata":{"gateway":{"cost":"0.0001"}}}`))
	}))
	defer srv.Close()

	g := NewGatewayDecider(aigateway.New("k", srv.URL), "")
	if g.Model() != DefaultModel {
		t.Errorf("Model() = %q, want the default %q", g.Model(), DefaultModel)
	}
	dec, err := g.Decide(context.Background(), "x", []Question{{Name: "a"}, {Name: "b"}, {Name: "c"}})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if dec.Yes["a"] != 0.8 {
		t.Errorf("a = %v, want 0.8", dec.Yes["a"])
	}
	if _, ok := dec.Yes["b"]; ok || len(dec.Refused) != 1 || dec.Refused[0] != "b" {
		t.Errorf("b: yes=%v refused=%v, want a refusal and no probability", dec.Yes, dec.Refused)
	}
	if dec.Yes["c"] != 1 {
		t.Errorf("c = %v, want the unnamed third answer matched by position and clamped to 1", dec.Yes["c"])
	}
	if dec.Cost != 0.0001 {
		t.Errorf("Cost = %v, want 0.0001", dec.Cost)
	}
}
