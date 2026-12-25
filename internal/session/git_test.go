package session

import "testing"

func TestSessionCwd(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ home, rel, want string }{
		{"", "", HomeDir},
		{"/h", "", "/h"},
		{"/h", " . ", "/h"},
		{"/h", "projects/demo/", "/h/projects/demo"},
		{"/h", "a/../b", "/h/b"},
		{"/h", "/etc", "/h"},
		{"/h", "..", "/h"},
		{"/h", "../x", "/h"},
		{"/h", "a/../../x", "/h"},
		{"", "p", HomeDir + "/p"},
	} {
		if got := sessionCwd(c.home, c.rel); got != c.want {
			t.Errorf("sessionCwd(%q, %q) = %q, want %q", c.home, c.rel, got, c.want)
		}
	}
}

func TestCommandDir(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ command, cwd, want string }{
		{"cd /home/agent/agenthold && git status", "", "/home/agent/agenthold"},
		{"cd ~/agenthold/web && bun test", "", "agenthold/web"},
		{"cd $HOME/repo; make", "", "repo"},
		{`cd "my repo" && ls`, "", "my repo"},
		{"/bin/bash -lc 'cd /home/agent/x && go test ./...'", "/home/agent", "/home/agent/x"},
		{"go test ./...", "/home/agent/y", "/home/agent/y"},
		{"cd /a && cd b", "", "/a/b"},
		{"cd agenthold", "", "agenthold"},
		{"cd - && ls", "", ""},
		{"cd $DIR && ls", "", ""},
		{"echo abcd /tmp", "", ""},
		{"str_replace", "", ""},
	} {
		if got := commandDir(c.command, c.cwd); got != c.want {
			t.Errorf("commandDir(%q, %q) = %q, want %q", c.command, c.cwd, got, c.want)
		}
	}
}
