package sandboxd

import "testing"

func TestParseGitHead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		out  string
		want gitHead
	}{
		"clean, no upstream": {"# branch.oid 1234\n# branch.head main\n", gitHead{branch: "main"}},
		"unborn, untracked":  {"# branch.oid (initial)\n# branch.head main\n? a.txt\n", gitHead{branch: "main", dirty: true}},
		"diverged": {
			"# branch.oid 1234\n# branch.head feat/x\n# branch.upstream origin/feat/x\n# branch.ab +2 -13\n",
			gitHead{branch: "feat/x", ahead: 2, behind: 13},
		},
		"upstream gone": {"# branch.oid 1234\n# branch.head x\n# branch.upstream origin/x\n", gitHead{branch: "x"}},
		"detached, modified": {
			"# branch.oid 1234\n# branch.head (detached)\n1 .M N... 100644 100644 100644 12 12 README.md\n",
			gitHead{detached: true, dirty: true},
		},
	} {
		if got := parseGitHead(c.out); got != c.want {
			t.Errorf("%s: got %+v, want %+v", name, got, c.want)
		}
	}
}
