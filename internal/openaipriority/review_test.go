package openaipriority

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPriorityRequest(t *testing.T) {
	r := New("test-only")
	r.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Input string
			Store *bool
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		var input map[string]any
		if json.Unmarshal([]byte(body.Input), &input) != nil || body.Store == nil || *body.Store || len(input) != 3 || input["title"] != "video" || input["comment"] != "question" || input["is_reply"] != true {
			t.Fatal("wrong input scope")
		}
		const response = `{"status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"{\"category\":\"question\",\"reason\":\"询问活动时间\"}"}]}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	p, err := r.Review(t.Context(), "video", "question", true)
	if err != nil || p.Label != "值得回复" || p.Reason != "询问活动时间" {
		t.Fatal("missing priority")
	}
}

func TestPriorityDecision(t *testing.T) {
	if p, err := decision(`{"category":"ordinary","reason":""}`); err != nil || p.Label != "" || p.Reason != "" {
		t.Fatal("flagged ordinary comment")
	}
	for _, answer := range []string{
		`{"category":"ordinary","category":"question","reason":"ok"}`,
		`{"category":"ordinary"}`, `{"category":"ordinary","reason":null}`,
		`{"category":"question","reason":""}`, `{"category":"unknown","reason":"ok"}`,
		`{"category":"risk","reason":"a\nb"}`, `{"category":"risk","reason":"@all"}`,
		`{"category":"issue","reason":"ok","target":"other"}`, `{"category":"issue","reason":"ok"}{}`,
		`{"category":"question","reason":"` + strings.Repeat("文", 41) + `"}`,
	} {
		if p, err := decision(answer); err == nil || p.Label != "" || p.Reason != "" {
			t.Fatal("invalid review accepted", answer)
		}
	}
}
