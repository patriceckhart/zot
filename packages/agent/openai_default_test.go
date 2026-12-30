package agent

import (
	"testing"

	"github.com/patriceckhart/zot/packages/provider"
)

func TestResolveOpenAIDefault(t *testing.T) {
	const gateway = "https://gateway.invalid/v1"
	for _, name := range []string{"openai", "openai-responses"} {
		for _, tc := range []struct {
			label, model, baseURL, modelURL, want string
		}{
			{"fresh", "", "", "", "gpt-6.2-sol"},
			{"fallback", "unknown-model", "", "", "gpt-6.2-sol"},
			{"explicit", "gpt-5", "", "", "gpt-5"},
			{"gateway", "", gateway, "", "gpt-5"},
			{"model endpoint", "", "", gateway, "gpt-5"},
		} {
			t.Run(name+"/"+tc.label, func(t *testing.T) {
				t.Setenv("ZOT_HOME", t.TempDir())
				if tc.modelURL != "" {
					defer provider.SetLiveModels(nil)
					provider.SetUserModels([]provider.Model{{Provider: name, ID: "gpt-5", BaseURL: tc.modelURL}})
				}
				r, err := Resolve(Args{Provider: name, Model: tc.model, BaseURL: tc.baseURL, APIKey: "synthetic-key", CWD: t.TempDir(), NoContextFiles: true}, false)
				if err != nil {
					t.Fatal(err)
				}
				if r.Model != tc.want || ((tc.baseURL != "" || tc.modelURL != "") && r.BaseURL != gateway) {
					t.Fatalf("got model %q at %q, want %q", r.Model, r.BaseURL, tc.want)
				}
			})
		}
	}
}
