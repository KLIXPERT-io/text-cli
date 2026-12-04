package aigateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KLIXPERT-io/text-cli/internal/errs"
)

func TestNewNormalisesTheBaseURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty is the public gateway", in: "", want: DefaultBaseURL},
		{name: "a trailing slash is dropped", in: "https://proxy.example/", want: "https://proxy.example"},
		{name: "the dashboard's /v1 is dropped so paths do not double it", in: "https://ai-gateway.vercel.sh/v1", want: "https://ai-gateway.vercel.sh"},
		{name: "/v1/ with a slash too", in: "https://ai-gateway.vercel.sh/v1/", want: "https://ai-gateway.vercel.sh"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := New("k", tc.in).BaseURL; got != tc.want {
				t.Fatalf("BaseURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveKeyPrefersTheEnvironment(t *testing.T) {
	tests := []struct {
		name       string
		env        string
		configured string
		want       string
	}{
		{name: "env wins over config", env: "from-env", configured: "from-config", want: "from-env"},
		{name: "config when env is empty", env: "", configured: " from-config ", want: "from-config"},
		{name: "nothing anywhere", env: "", configured: "", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvAPIKey, tc.env)
			if got := ResolveKey(tc.configured); got != tc.want {
				t.Fatalf("ResolveKey = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDecideSendsTheDecisionsRequestAndDecodesTheAnswer(t *testing.T) {
	var (
		gotPath, gotAuth string
		gotBody          DecideRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"model":"typesafe-ai/jev","answers":[
			{"type":"predicate","name":"a","probability":0.91},
			{"type":"refusal","name":"b"}],
			"usage":{"input_tokens":120,"output_tokens":0,"total_tokens":120},
			"provider_metadata":{"gateway":{"cost":"0.00000504","generationId":"gen_1"}}}`))
	}))
	defer srv.Close()

	c := New("vck_test", srv.URL)
	resp, err := c.Decide(context.Background(), DecideRequest{
		Model: "typesafe-ai/jev",
		Input: "Wirkt garantiert.",
		Questions: []Question{
			{Type: QuestionPredicate, Name: "a", Instructions: "Is it a guarantee?"},
			{Type: QuestionPredicate, Name: "b", Instructions: "Is it something else?"},
		},
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if gotPath != "/v1/decisions" {
		t.Errorf("path = %q, want /v1/decisions", gotPath)
	}
	if gotAuth != "Bearer vck_test" {
		t.Errorf("Authorization = %q, want the bearer key", gotAuth)
	}
	if gotBody.Model != "typesafe-ai/jev" || len(gotBody.Questions) != 2 || gotBody.Questions[0].Type != QuestionPredicate {
		t.Errorf("request body = %+v, want the model and two predicate questions", gotBody)
	}
	if len(resp.Answers) != 2 || resp.Answers[0].Probability == nil || *resp.Answers[0].Probability != 0.91 {
		t.Fatalf("answers = %+v, want a 0.91 predicate first", resp.Answers)
	}
	if resp.Answers[1].Type != AnswerRefusal || resp.Answers[1].Probability != nil {
		t.Errorf("second answer = %+v, want a refusal without a probability", resp.Answers[1])
	}
	if got := resp.Cost(); got != 0.00000504 {
		t.Errorf("Cost() = %v, want 0.00000504", got)
	}
}

func TestDecideRefusesWithoutAKeyBeforeAnyRequest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	_, err := New("", srv.URL).Decide(context.Background(), DecideRequest{Model: "m"})
	var e *errs.E
	if !errors.As(err, &e) || e.Code != errs.CodeAuthMissing {
		t.Fatalf("err = %v, want auth_missing", err)
	}
	if called {
		t.Error("a request was sent without a key")
	}
}

func TestTranslateMapsStatusesOntoErrorCodes(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		retryAfter string
		hadKey     bool
		wantCode   errs.Code
		wantRetry  bool
		wantAfter  int
		wantInMsg  string
	}{
		{name: "401 without a key asks for one", status: 401, body: `{"error":{"message":"missing"}}`, wantCode: errs.CodeAuthMissing},
		{name: "401 with a key says the key is wrong", status: 401, body: `{"error":{"message":"invalid key"}}`, hadKey: true, wantCode: errs.CodeAuthDenied, wantInMsg: "invalid key"},
		{name: "403 is the plan, not the key", status: 403, body: `{"error":{"message":"model not allowed"}}`, hadKey: true, wantCode: errs.CodeAuthDenied, wantInMsg: "model not allowed"},
		{name: "402 is credits and is not retriable", status: 402, body: `{"error":{"message":"no balance"}}`, hadKey: true, wantCode: errs.CodeQuotaExceeded},
		{name: "429 is retriable after the reported delay", status: 429, body: `{"error":{"message":"slow down"}}`, retryAfter: "7", hadKey: true, wantCode: errs.CodeRateLimited, wantRetry: true, wantAfter: 7},
		{name: "a 400 names the offending parameter", status: 400, body: `{"error":{"message":"must not be empty","type":"invalid_request_error","param":"questions"}}`, hadKey: true, wantCode: errs.CodeInvalidArgs, wantInMsg: "questions: must not be empty"},
		{name: "404 is an unknown model", status: 404, body: `{"error":{"message":"model not found"}}`, hadKey: true, wantCode: errs.CodeInvalidArgs, wantInMsg: "model not found"},
		{name: "504 is a timeout and retriable", status: 504, body: ``, hadKey: true, wantCode: errs.CodeNetworkUnreachable, wantRetry: true},
		{name: "529 overloaded is a retriable 5xx", status: 529, body: `{"message":"Overloaded","error_type":"overloaded_error"}`, hadKey: true, wantCode: errs.CodeAPI5xx, wantRetry: true, wantInMsg: "Overloaded"},
		{name: "an HTML error page is truncated, not echoed", status: 502, body: "<html>" + string(make([]byte, 1000)) + "</html>", hadKey: true, wantCode: errs.CodeAPI5xx, wantRetry: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := translate(tc.status, []byte(tc.body), tc.retryAfter, tc.hadKey)
			if e.Code != tc.wantCode {
				t.Errorf("code = %s, want %s (%s)", e.Code, tc.wantCode, e.Message)
			}
			if e.Retriable != tc.wantRetry {
				t.Errorf("retriable = %v, want %v", e.Retriable, tc.wantRetry)
			}
			if e.RetryAfterSec != tc.wantAfter {
				t.Errorf("retry after = %d, want %d", e.RetryAfterSec, tc.wantAfter)
			}
			if tc.wantInMsg != "" && !strings.Contains(e.Message, tc.wantInMsg) {
				t.Errorf("message %q does not contain %q", e.Message, tc.wantInMsg)
			}
			if len(e.Message) > 400 {
				t.Errorf("message is %d bytes; an error page must be truncated", len(e.Message))
			}
		})
	}
}

func TestCostIgnoresWhatIsNotANumber(t *testing.T) {
	tests := []struct {
		name string
		cost string
		want float64
	}{
		{name: "a decimal string", cost: "0.0012", want: 0.0012},
		{name: "missing", cost: "", want: 0},
		{name: "garbage", cost: "n/a", want: 0},
		{name: "negative is not a cost", cost: "-1", want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var r DecideResponse
			r.ProviderMetadata.Gateway.Cost = tc.cost
			if got := r.Cost(); got != tc.want {
				t.Fatalf("Cost() = %v, want %v", got, tc.want)
			}
		})
	}
}
