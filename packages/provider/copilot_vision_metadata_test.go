package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestModelSupportsVision(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input []string
		want  *bool
	}{
		{"nil", nil, nil},
		{"empty", []string{}, nil},
		{"text", []string{"text"}, visionBool(false)},
		{"audio", []string{"audio"}, visionBool(false)},
		{"image", []string{"text", "image"}, visionBool(true)},
		{"case insensitive", []string{"TEXT", "ImAgE"}, visionBool(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Model{Input: tc.input}).SupportsVision(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("SupportsVision = %v, want %v", got, tc.want)
			}
		})
	}
}

func visionBool(v bool) *bool { return &v }

func copilotVisionCatalogModel(t *testing.T, id string) Model {
	t.Helper()
	for _, m := range Catalog {
		if m.Provider == "github-copilot" && m.ID == id {
			return m
		}
	}
	t.Fatalf("missing curated model %q", id)
	return Model{}
}

func TestParseCopilotModelsVisionMetadata(t *testing.T) {
	for _, id := range []string{"claude-sonnet-5", "gpt-5.4", "gemini-4-argon", "grok-4.6", "unknown-synthetic-model"} {
		for _, tc := range []struct {
			name, supports string
			input          []string
		}{
			{"absent", `{}`, nil},
			{"null", `{"vision":null}`, nil},
			{"false", `{"vision":false}`, []string{"text"}},
			{"true", `{"vision":true}`, []string{"text", "image"}},
		} {
			t.Run(id+"/"+tc.name, func(t *testing.T) {
				body := fmt.Sprintf(`{"data":[{"id":%q,"model_picker_enabled":true,"capabilities":{"supports":%s}}]}`, id, tc.supports)
				models, err := parseCopilotModels([]byte(body), false)
				if err != nil || len(models) != 1 {
					t.Fatalf("models = %+v, error = %v", models, err)
				}
				want := Model{Provider: "github-copilot", ID: id, DisplayName: id}
				if id != "unknown-synthetic-model" {
					want = copilotVisionCatalogModel(t, id)
				}
				want.Source, want.Speculative, want.Input = "live", false, tc.input
				if !reflect.DeepEqual(models[0], want) {
					t.Fatalf("metadata = %+v, want %+v", models[0], want)
				}
				ids, err := parseCopilotAvailableModels([]byte(body), false)
				if err != nil || !reflect.DeepEqual(ids, []string{id}) {
					t.Fatalf("compatibility IDs = %v, error = %v", ids, err)
				}
			})
		}
	}
}

func TestParseCopilotModelsVisionSelection(t *testing.T) {
	body := []byte(`{"data":[
		{"id":"","model_picker_enabled":true},
		{"id":"no-tools","model_picker_enabled":true,"capabilities":{"supports":{"vision":true,"tool_calls":false}}},
		{"id":"disabled","model_picker_enabled":true,"policy":{"state":"disabled"},"capabilities":{"supports":{"vision":true}}},
		{"id":"enabled","policy":{"state":"enabled"},"capabilities":{"supports":{"vision":false}}},
		{"id":"enabled","model_picker_enabled":true,"capabilities":{"supports":{"vision":true}}}
	]}`)
	for _, fallback := range []bool{false, true} {
		models, err := parseCopilotModels(body, fallback)
		if err != nil {
			t.Fatal(err)
		}
		if !fallback && len(models) != 0 {
			t.Fatalf("enterprise fallback returned %+v", models)
		}
		if fallback && (len(models) != 1 || models[0].ID != "enabled" || !reflect.DeepEqual(models[0].Input, []string{"text"})) {
			t.Fatalf("individual fallback = %+v", models)
		}
	}
	for _, body := range []string{`{}`, `{"data":null}`, `{"data":{}}`, `{"data":[{"capabilities":{"supports":{"vision":"true"}}}]}`} {
		if _, err := parseCopilotModels([]byte(body), true); err == nil {
			t.Fatalf("accepted invalid response %s", body)
		}
	}
}

func TestDiscoverCopilotModelsVisionHTTP(t *testing.T) {
	for _, status := range []int{200, 403, 429} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer synthetic-session-token" || r.Header.Get("X-GitHub-Api-Version") != "2026-06-01" || r.Header.Get("Copilot-Integration-Id") != "vscode-chat" {
					t.Error("incorrect discovery request")
				}
				w.WriteHeader(status)
				if status != 200 {
					fmt.Fprint(w, "sensitive-response-body")
					return
				}
				fmt.Fprint(w, `{"data":[{"id":"gpt-5.4","model_picker_enabled":true,"capabilities":{"supports":{"vision":true}}},{"id":"text-only","model_picker_enabled":true,"capabilities":{"supports":{"vision":false}}},{"id":"unknown","model_picker_enabled":true},{"id":"hidden","policy":{"state":"enabled"}}]}`)
			}))
			defer srv.Close()
			pat := seedCopilotTestToken(t, srv.URL)
			models, err := DiscoverCopilotModels(context.Background(), pat)
			if status == 200 {
				if err != nil || len(models) != 3 {
					t.Fatalf("models = %+v, error = %v", models, err)
				}
				want := copilotVisionCatalogModel(t, "gpt-5.4")
				want.Source, want.Speculative, want.Input = "live", false, []string{"text", "image"}
				if !reflect.DeepEqual(models[0], want) || !reflect.DeepEqual(models[1].SupportsVision(), visionBool(false)) || models[2].SupportsVision() != nil {
					t.Fatalf("incorrect discovered metadata: %+v", models)
				}
				ids, err := DiscoverCopilotAvailableModels(context.Background(), pat)
				if err != nil || !reflect.DeepEqual(ids, []string{"gpt-5.4", "text-only", "unknown"}) {
					t.Fatalf("compatibility IDs = %v, error = %v", ids, err)
				}
			} else if err == nil || strings.Contains(err.Error(), "sensitive-response-body") {
				t.Fatalf("unexpected error: %v", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := DiscoverCopilotModels(ctx, pat); err == nil {
				t.Error("cancellation ignored")
			}
		})
	}
}

func TestCopilotVisionMetadataMergeAndManaged(t *testing.T) {
	activeMu.Lock()
	previousManaged := append([]Model(nil), managedModels...)
	activeMu.Unlock()
	t.Cleanup(func() { SetManagedModels(previousManaged) })
	for _, vision := range []string{"null", "false", "true"} {
		t.Run(vision, func(t *testing.T) {
			body := fmt.Sprintf(`{"data":[{"id":"gpt-5.4","model_picker_enabled":true,"capabilities":{"supports":{"vision":%s}}},{"id":"synthetic-new","model_picker_enabled":true,"capabilities":{"supports":{"vision":%s}}}]}`, vision, vision)
			models, err := parseCopilotModels([]byte(body), false)
			if err != nil {
				t.Fatal(err)
			}
			merged := MergeCatalog(models)
			for _, want := range models {
				found := false
				for _, got := range merged {
					if got.Provider == want.Provider && got.ID == want.ID {
						found = true
						if !reflect.DeepEqual(got, want) {
							t.Fatalf("merge lost metadata: %+v, want %+v", got, want)
						}
					}
				}
				if !found {
					t.Fatalf("merge dropped %s", want.ID)
				}
			}
			SetManagedModelsForProvider("github-copilot", models)
			for _, want := range models {
				got, err := FindModel(want.Provider, want.ID)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("managed metadata = %+v, want %+v, error = %v", got, want, err)
				}
			}
		})
	}
}

func TestMergeCatalogInputOverlayPreservesCuratedMetadata(t *testing.T) {
	for _, input := range [][]string{nil, {}, {"text"}, {"text", "image"}} {
		live := Model{Provider: "github-copilot", ID: "gpt-5.4", Input: input}
		want := copilotVisionCatalogModel(t, live.ID)
		want.Source, want.Speculative = "live", false
		if len(input) > 0 {
			want.Input = append([]string(nil), input...)
		}
		for _, got := range MergeCatalog([]Model{live}) {
			if got.Provider == live.Provider && got.ID == live.ID {
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("sparse overlay lost curated metadata: %+v, want %+v", got, want)
				}
			}
		}
	}
}
