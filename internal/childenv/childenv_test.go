package childenv

import (
	"slices"
	"testing"
)

func TestFilter(t *testing.T) {
	env := []string{"PATH=/bin", "OPENAI_API_KEY=synthetic", "LC_ALL=C", "GOFLAGS=-v", "GOFLAGS_SECRET=x", "EMPTY=", "=C:=C:\\", "broken", "Path=mixed"}
	got := filter(env, []string{"PATH", "LC_*", "GOFLAGS", "EMPTY", "*"}, false)
	if want := []string{"PATH=/bin", "LC_ALL=C", "GOFLAGS=-v", "EMPTY="}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := filter(env, []string{"path"}, true); !slices.Equal(got, []string{"PATH=/bin", "Path=mixed"}) {
		t.Fatalf("case-insensitive: %q", got)
	}
}

func TestRestrictAndRestore(t *testing.T) {
	t.Setenv("CHILDENV_TEST_API_KEY", "synthetic")
	t.Setenv("CHILDENV_TEST_EXTRA", "yes")
	const secret, extra = "CHILDENV_TEST_API_KEY=synthetic", "CHILDENV_TEST_EXTRA=yes"
	if !slices.Contains(Environ(), secret) {
		t.Fatal("the default must inherit everything")
	}
	restore := Restrict([]string{"CHILDENV_TEST_EXTRA"})
	if env := Environ(); slices.Contains(env, secret) || !slices.Contains(env, extra) {
		t.Fatal("restriction not applied")
	}
	restore()
	if !slices.Contains(Environ(), secret) {
		t.Fatal("restriction not lifted")
	}
}
