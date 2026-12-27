package sandboxd

import (
	"flag"
	"testing"
)

func TestParseOperand(t *testing.T) {
	for _, args := range [][]string{{"source", "--org", "--skill", "abc"}, {"--org", "source", "--skill=abc"}, {"--org", "--skill", "abc", "source"}} {
		fs := flag.NewFlagSet("install", flag.ContinueOnError)
		org := fs.Bool("org", false, "")
		skill := fs.String("skill", "", "")
		got, err := parseOperand(fs, args)
		if err != nil || got != "source" || !*org || *skill != "abc" {
			t.Fatalf("%v: %q %v %q %v", args, got, *org, *skill, err)
		}
	}
}
