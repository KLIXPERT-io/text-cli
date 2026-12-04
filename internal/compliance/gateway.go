package compliance

import (
	"context"
	"strings"

	"github.com/KLIXPERT-io/text-cli/internal/aigateway"
)

// DefaultModel is the decision model asked when none is configured: TypeSafe's
// Jev, a model that answers typed questions with calibrated probabilities and
// does not generate text. Any decision model the gateway serves works in its
// place — this is a default, not a dependency.
const DefaultModel = "typesafe-ai/jev"

// GatewayDecider asks a decision model through the Vercel AI Gateway.
//
// It is the only Decider, and there is deliberately no registry of them: the
// gateway already is the layer that puts many providers behind one API, so a
// different model is a --model value, not a new backend.
type GatewayDecider struct {
	client *aigateway.Client
	model  string
}

// NewGatewayDecider builds a decider. An empty model is DefaultModel.
func NewGatewayDecider(c *aigateway.Client, model string) *GatewayDecider {
	m := strings.TrimSpace(model)
	if m == "" {
		m = DefaultModel
	}
	return &GatewayDecider{client: c, model: m}
}

func (g *GatewayDecider) Model() string { return g.model }

// Decide asks every question as a predicate. Answers are matched by name, and
// by position for an answer that came back without one — the API returns them
// in question order.
func (g *GatewayDecider) Decide(ctx context.Context, input string, qs []Question) (*Decision, error) {
	req := aigateway.DecideRequest{Model: g.model, Input: input, Questions: make([]aigateway.Question, len(qs))}
	for i, q := range qs {
		req.Questions[i] = aigateway.Question{Type: aigateway.QuestionPredicate, Name: q.Name, Instructions: q.Instructions}
	}
	resp, err := g.client.Decide(ctx, req)
	if err != nil {
		return nil, err
	}
	dec := &Decision{Yes: make(map[string]float64, len(qs)), Cost: resp.Cost()}
	for i, a := range resp.Answers {
		name := a.Name
		if name == "" && i < len(qs) {
			name = qs[i].Name
		}
		switch {
		case a.Type == aigateway.AnswerRefusal:
			dec.Refused = append(dec.Refused, name)
		case a.Probability != nil:
			dec.Yes[name] = clamp01(*a.Probability)
		}
	}
	return dec, nil
}
