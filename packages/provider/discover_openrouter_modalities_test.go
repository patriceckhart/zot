package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestDiscoverOpenRouterInputModalities(t *testing.T) {
	image, text := true, false
	for _, tc := range []struct {
		name, metadata string
		input          []string
		vision         *bool
	}{
		{"missing architecture", ``, nil, nil},
		{"null architecture", `,"architecture":null`, nil, nil},
		{"missing modalities", `,"architecture":{}`, nil, nil},
		{"null modalities", `,"architecture":{"input_modalities":null}`, nil, nil},
		{"empty modalities", `,"architecture":{"input_modalities":[]}`, []string{}, nil},
		{"image", `,"architecture":{"input_modalities":["text","image"]}`, []string{"text", "image"}, &image},
		{"text", `,"architecture":{"input_modalities":["text"]}`, []string{"text"}, &text},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/models" {
					t.Errorf("wrong endpoint: %s", r.URL.Path)
				}
				fmt.Fprintf(w, `{"data":[{"id":"synthetic-model"%s}]}`, tc.metadata)
			}))
			defer srv.Close()
			models, err := DiscoverOpenRouter(context.Background(), srv.URL)
			if err != nil || len(models) != 1 {
				t.Fatalf("models=%v err=%v", models, err)
			}
			if !reflect.DeepEqual(models[0].Input, tc.input) || !reflect.DeepEqual(models[0].SupportsVision(), tc.vision) {
				t.Fatalf("Input=%v vision=%v; want Input=%v vision=%v", models[0].Input, models[0].SupportsVision(), tc.input, tc.vision)
			}
		})
	}
}
