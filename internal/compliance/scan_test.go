package compliance

import (
	"strings"
	"testing"

	"github.com/KLIXPERT-io/text-cli/internal/textproc"
)

func hwg(t *testing.T) Policy {
	t.Helper()
	p, ok := Get("hwg")
	if !ok {
		t.Fatal("the hwg policy is not registered")
	}
	return p
}

func analyze(t *testing.T, text string) *textproc.Doc {
	t.Helper()
	d, err := textproc.Analyze(text, textproc.LangGerman)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	return d
}

type hit struct{ check, excerpt string }

func hits(fs []Finding) []hit {
	out := make([]hit, len(fs))
	for i, f := range fs {
		out[i] = hit{f.Check, f.Excerpt}
	}
	return out
}

func TestScanFlagsTheWordingTheGuidesName(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []hit
	}{
		{name: "a success guarantee", text: "Die Behandlung wirkt garantiert.", want: []hit{{"hwg-3-2a", "garantiert"}}},
		{name: "the specific guarantee beats the generic one", text: "Garantierter Erfolg nach drei Sitzungen.", want: []hit{{"hwg-3-2a", "Garantierter Erfolg"}}},
		{name: "a compound guarantee", text: "Mit unserer Zufriedenheitsgarantie.", want: []hit{{"hwg-3-2a", "Zufriedenheitsgarantie"}}},
		{name: "no side effects", text: "Völlig ohne Nebenwirkungen.", want: []hit{{"hwg-3-2b", "ohne Nebenwirkungen"}}},
		{name: "an intensified safety claim takes the inflected ending", text: "Das Mittel ist völlig unbedenklich und gilt als absolut ungefährlicher Eingriff.", want: []hit{{"hwg-3-2b", "völlig unbedenklich"}, {"hwg-3-2b", "absolut ungefährlicher"}}},
		{name: "a cure claim", text: "Akupunktur heilt Migräne.", want: []hit{{"hwg-3-1", "heilt"}}},
		{name: "a proof claim", text: "Die Wirkung ist klinisch bewiesen.", want: []hit{{"hwg-3-1", "klinisch bewiesen"}}},
		{name: "an umlaut at the start of a pattern", text: "Ärzte empfehlen unsere Methode.", want: []hit{{"hwg-11-1-2", "Ärzte empfehlen"}}},
		{name: "a plural ending after an inflection", text: "Unsere Spezialistinnen beraten Sie.", want: []hit{{"hwg-3-3b", "Spezialistinnen"}}},
		{name: "before and after pictures", text: "Hier finden Sie unsere Vorher-Nachher-Bilder.", want: []hit{{"hwg-11-1-s3", "Vorher-Nachher-Bilder"}}},
		{name: "a comparison with another treatment", text: "Sanfter als Kortison und ersetzt die OP.", want: []hit{{"hwg-11-2", "Sanfter als Kortison"}, {"hwg-11-2", "ersetzt die OP"}}},
		{name: "a case count with words between number and noun", text: "Mit über 55.000 erfolgreichen operativen Behandlungen.", want: []hit{{"hwg-3-3b", "über 55.000 erfolgreichen operativen Behandlungen"}}},
		{name: "a plural superlative", text: "Wir setzen modernste Technologien ein.", want: []hit{{"hwg-3-3a", "modernste Technologien"}}},
		{name: "a raffle", text: "Jetzt am Gewinnspiel teilnehmen.", want: []hit{{"hwg-11-1-13", "Gewinnspiel"}}},
		{name: "two checks on one phrase are two findings", text: "Ein Gutschein für eine kostenlose Probe.", want: []hit{{"hwg-11-1-14", "Gutschein"}, {"hwg-11-1-14", "kostenlose Probe"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := hits(Scan(analyze(t, tc.text), hwg(t)))
			if len(got) != len(tc.want) {
				t.Fatalf("hits = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("hit %d = %v, want %v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestScanStaysQuietWhereTheWordingIsNotTheClaim(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{name: "a pattern inside a longer word is not the word", text: "Die Heiltherapie und die Garantiezeit sind getrennt geregelt."},
		{name: "a negated guarantee", text: "Ein Erfolg ist nicht garantiert."},
		{name: "a negated risk", text: "Kein Eingriff ist nicht ohne Risiko."},
		{name: "keine Garantie is the honest version", text: "Wir geben keine Garantie auf das Ergebnis."},
		{name: "plain practice information", text: "Unsere Praxis liegt zentral in München. Termine nach Vereinbarung."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Scan(analyze(t, tc.text), hwg(t)); len(got) != 0 {
				t.Fatalf("hits = %v, want none", hits(got))
			}
		})
	}
}

// The contract every consumer of these offsets relies on, in the language
// where it is easiest to break: "ä" is two bytes.
func TestScanExcerptIsExactlyTheSpan(t *testing.T) {
	text := "Ärztlich empfohlen: Dr. Müller ist Deutschlands führender Spezialist. " +
		"Die Behandlung ist schmerzfrei, nebenwirkungsfrei und wirkt garantiert."
	d := analyze(t, text)
	fs := Scan(d, hwg(t))
	if len(fs) == 0 {
		t.Fatal("no findings on a text full of them")
	}
	for _, f := range fs {
		if f.Excerpt != text[f.Start:f.End] {
			t.Errorf("%s: excerpt %q != text[%d:%d] %q", f.Check, f.Excerpt, f.Start, f.End, text[f.Start:f.End])
		}
		if f.Sentence < 1 || f.Sentence > len(d.Sentences) {
			t.Errorf("%s: sentence %d out of range", f.Check, f.Sentence)
			continue
		}
		s := d.Sentences[f.Sentence-1]
		if f.Start < s.Start || f.End > s.End {
			t.Errorf("%s: span [%d,%d] outside its sentence [%d,%d]", f.Check, f.Start, f.End, s.Start, s.End)
		}
		if f.Source != SourcePattern || f.Probability != nil {
			t.Errorf("%s: source %q with probability %v, want a bare pattern hit", f.Check, f.Source, f.Probability)
		}
	}
}

func TestHWGPolicyIsWellFormed(t *testing.T) {
	p := hwg(t)
	if Default() != "hwg" {
		t.Errorf("Default() = %q, want hwg while it is the only policy", Default())
	}
	if !p.Supports(textproc.LangGerman) || p.Supports(textproc.LangEnglish) {
		t.Errorf("languages = %v, want German only", p.Languages)
	}
	wantChecks := []string{"hwg-3-1", "hwg-3-2a", "hwg-3-2b", "hwg-3-2c", "hwg-3-3a", "hwg-3-3b",
		"hwg-11-1-2", "hwg-11-1-3", "hwg-11-1-7", "hwg-11-1-11", "hwg-11-1-12", "hwg-11-1-13", "hwg-11-1-14", "hwg-11-1-s3", "hwg-11-2"}
	for _, id := range wantChecks {
		c, ok := p.Check(id)
		if !ok {
			t.Errorf("check %s is missing", id)
			continue
		}
		if !strings.HasSuffix(c.Law, "HWG") {
			t.Errorf("%s: law %q does not cite the HWG", id, c.Law)
		}
		if c.Suggestion == "" {
			t.Errorf("%s: no suggestion", id)
		}
	}
	if len(p.Checks) != len(wantChecks) {
		t.Errorf("%d checks, want %d — a new one belongs in this list and in the docs", len(p.Checks), len(wantChecks))
	}
}

func TestRegisterRefusesAMalformedPolicy(t *testing.T) {
	good := Check{ID: "x-1", Law: "§ 1", Title: "t", Scope: ScopeSentence, Question: "q?", Message: "m"}
	tests := []struct {
		name   string
		policy Policy
	}{
		{name: "no name", policy: Policy{Languages: []string{"de"}, Checks: []Check{good}}},
		{name: "no languages", policy: Policy{Name: "t-nolang", Checks: []Check{good}}},
		{name: "no checks", policy: Policy{Name: "t-nochecks", Languages: []string{"de"}}},
		{name: "a duplicate check id", policy: Policy{Name: "t-dup", Languages: []string{"de"}, Checks: []Check{good, good}}},
		{name: "a check without a question", policy: Policy{Name: "t-noq", Languages: []string{"de"}, Checks: []Check{{ID: "x-2", Law: "§ 1", Scope: ScopeSentence, Message: "m"}}}},
		{name: "a check without a scope", policy: Policy{Name: "t-noscope", Languages: []string{"de"}, Checks: []Check{{ID: "x-3", Law: "§ 1", Question: "q?", Message: "m"}}}},
		{name: "a pattern without a risk", policy: Policy{Name: "t-norisk", Languages: []string{"de"}, Checks: []Check{{ID: "x-4", Law: "§ 1", Scope: ScopeSentence, Question: "q?", Message: "m", Patterns: []Pattern{{Expr: "a"}}}}}},
		{name: "a pattern that does not compile", policy: Policy{Name: "t-badre", Languages: []string{"de"}, Checks: []Check{{ID: "x-5", Law: "§ 1", Scope: ScopeSentence, Question: "q?", Message: "m", Patterns: []Pattern{{Expr: "(", Risk: RiskLow}}}}}},
		{name: "a duplicate policy", policy: Policy{Name: "hwg", Languages: []string{"de"}, Checks: []Check{good}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("Register did not panic")
				}
			}()
			Register(tc.policy)
		})
	}
}

func TestRiskForBandsTheProbability(t *testing.T) {
	tests := []struct {
		name string
		p    float64
		want Risk
		ok   bool
	}{
		{name: "more likely no than yes is not reported", p: 0.49, ok: false},
		{name: "a coin flip leaning yes is low", p: 0.5, want: RiskLow, ok: true},
		{name: "medium starts at 0.65", p: 0.65, want: RiskMedium, ok: true},
		{name: "high is near certain", p: 0.85, want: RiskHigh, ok: true},
		{name: "certain", p: 1, want: RiskHigh, ok: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := RiskFor(tc.p)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("RiskFor(%v) = %q, %v; want %q, %v", tc.p, got, ok, tc.want, tc.ok)
			}
		})
	}
}
