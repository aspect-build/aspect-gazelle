package gazelle

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/bazelbuild/bazel-gazelle/language"
)

type fakeLang struct {
	language.Language
	name string
}

func (l fakeLang) Name() string { return l.name }

func TestWarnUnknownLangs(t *testing.T) {
	langs := []language.Language{fakeLang{name: "go"}, fakeLang{name: "py"}}

	cases := []struct {
		name      string
		langNames []string
		want      []string
	}{
		{name: "no filter"},
		{name: "known languages", langNames: []string{"py", "go"}},
		{name: "unknown language", langNames: []string{"python"}, want: []string{"-lang=python "}},
		{name: "known and unknown languages", langNames: []string{"python", "go", "nonsense"}, want: []string{"-lang=python ", "-lang=nonsense "}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			prev := log.Writer()
			log.SetOutput(&out)
			defer log.SetOutput(prev)

			warnUnknownLangs(tc.langNames, langs)

			if got := strings.Count(out.String(), "\n"); got != len(tc.want) {
				t.Errorf("got %d warnings, want %d: %q", got, len(tc.want), out.String())
			}
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("missing %q in %q", want, out.String())
				}
			}
			if len(tc.want) > 0 && !strings.Contains(out.String(), "enabled languages: go, py") {
				t.Errorf("missing the enabled languages in %q", out.String())
			}
		})
	}
}
