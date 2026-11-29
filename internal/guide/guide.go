// Package guide holds the AGENTS.md files agenthold writes for agents: one
// into the workspace of every project thread and a minimal one into the
// home of agents for threads outside any project. Both are templates users
// customize in their settings; an empty template is the built-in default.
package guide

import (
	"context"
	"regexp"
	"strings"

	"github.com/gempir/agenthold/internal/store/db"
)

// Marker is in every file agenthold writes, so it can tell its own files
// from files people wrote.
const Marker = "This file is written by agenthold; changes to it are overwritten."

// DefaultProject is the template of a project thread's AGENTS.md. Variables:
//
//	{{name}}          the project's name
//	{{description}}   the project's description
//	{{layout}}        the repositories and folders of the workspace
//	{{workflow}}      how to work in this thread's workspace
//	{{repo_guides}}   an @import of every repository's own AGENTS.md
//	{{instructions}}  the project's instructions
const DefaultProject = `# Project {{name}}

{{description}}

` + Marker + `

## Layout

{{layout}}

## How to work here

{{workflow}}
- Use ` + "`project_status`" + ` to coordinate work with other threads and agents.
- Each repository can carry its own ` + "`AGENTS.md`" + `: read it before changing that repository.

{{instructions}}

{{repo_guides}}
`

// DefaultHome is the template of the AGENTS.md in an agent's home, for
// threads outside any project. It has no variables.
const DefaultHome = `# Home

` + Marker + `

This is your computer. Work in the directory you start in.
`

var blankRuns = regexp.MustCompile(`\n{3,}`)

// Render fills the {{variables}} of a template and tidies the blank lines
// that empty variables leave. Unknown variables stay as they are.
func Render(tmpl string, vars map[string]string) string {
	pairs := make([]string, 0, 2*len(vars))
	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	out := strings.NewReplacer(pairs...).Replace(strings.ReplaceAll(tmpl, "\r\n", "\n"))
	return strings.TrimSpace(blankRuns.ReplaceAllString(out, "\n\n")) + "\n"
}

// Templates are the guide templates in effect for a thread.
type Templates struct{ Project, Home string }

// Effective is a user's templates, the defaults where they set none.
func Effective(u db.User) Templates {
	t := Templates{Project: u.ProjectGuide, Home: u.HomeGuide}
	if strings.TrimSpace(t.Project) == "" {
		t.Project = DefaultProject
	}
	if strings.TrimSpace(t.Home) == "" {
		t.Home = DefaultHome
	}
	return t
}

// Stored is what to keep of a template the user set: nothing for the
// default (so it follows later changes of the default).
func Stored(tmpl, def string) string {
	tmpl = strings.ReplaceAll(tmpl, "\r\n", "\n")
	if strings.TrimSpace(tmpl) == "" || strings.TrimSpace(tmpl) == strings.TrimSpace(def) {
		return ""
	}
	return tmpl
}

// Lookup is the part of the store For reads.
type Lookup interface {
	GetUser(ctx context.Context, id string) (db.User, error)
	GetAgent(ctx context.Context, id string) (db.Agent, error)
}

// For returns the templates of the user who started sess; the defaults when
// that is no user (a thread an agent started falls back to its agent's owner).
func For(ctx context.Context, st Lookup, sess db.AgentSession) Templates {
	if u, err := st.GetUser(ctx, sess.CreatedBy); err == nil {
		return Effective(u)
	}
	if a, err := st.GetAgent(ctx, sess.AgentID); err == nil {
		if u, err := st.GetUser(ctx, a.OwnerID); err == nil {
			return Effective(u)
		}
	}
	return Templates{Project: DefaultProject, Home: DefaultHome}
}
