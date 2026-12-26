package sandboxd

import (
	"context"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/gempir/agenthold/internal/tunnel"
)

// A clone or worktree add writes its files and its index within the same
// second. Git cannot tell such files from ones changed right after, so every
// status and diff reads and hashes all of them again, until some git command
// writes a newer index. The daemon's own reads never do
// (GIT_OPTIONAL_LOCKS=0), so it writes one itself, once, after the checkout.

const (
	// indexRefreshDelay must be over a second: an index written in the same
	// second as the files does not help.
	indexRefreshDelay   = 2 * time.Second
	indexRefreshTimeout = 5 * time.Minute
)

type indexRefresh struct {
	top string
	at  time.Time
}

// refreshIndexLater queues an index refresh of the new work tree at top.
func (d *Daemon) refreshIndexLater(top string) {
	select {
	case d.refreshes <- indexRefresh{top: top, at: time.Now().Add(indexRefreshDelay)}:
	default: // only speed is lost
	}
}

func (d *Daemon) runIndexRefreshes(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-d.refreshes:
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(r.at)):
			}
			if err := d.refreshIndex(ctx, r.top); err != nil {
				d.log.Debug("git index refresh skipped", "repo", r.top, "err", err)
			}
		}
	}
}

// The refresh works on a copy, so index.lock, which makes the agent's own git
// commands fail while it exists, is held only to swap the copy in. $1 is the
// index. cp -p keeps the time git compares the files with, and a hard link to
// the index tells whether another git has replaced it since.
const (
	indexCopyScript = `set -eu
[ -f "$1" ]
[ ! -L "$1" ]
[ ! -e "$1.lock" ]
for s in "${1%/*}"/sharedindex.*; do [ ! -e "$s" ]; done
rm -f "$1.agenthold" "$1.agenthold-old"
ln "$1" "$1.agenthold-old"
cp -p "$1" "$1.agenthold"`
	// ln fails if another git holds the lock. mv is the only process started
	// while this holds it.
	indexSwapScript = `[ "$1" -ef "$1.agenthold-old" ] || exit 1
ln "$1.agenthold" "$1.lock" || exit 1
if [ "$1" -ef "$1.agenthold-old" ] && mv -f "$1.lock" "$1"; then exit 0; fi
rm -f "$1.lock"
exit 1`
	indexCleanScript = `rm -f "$1.agenthold" "$1.agenthold-old"`
)

// refreshIndex rewrites the index of the work tree at top with fresh file
// times. It gives up when another git is using or has changed the index.
func (d *Daemon) refreshIndex(ctx context.Context, top string) error {
	out, err := d.runGit(ctx, gitShortTimeout, top, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return err
	}
	index := strings.TrimSuffix(out, "\n")
	// Never killed: a swap cut short would leave index.lock behind.
	script := func(s string) error {
		return d.agentCommand(context.WithoutCancel(ctx), top, nil, "sh", "-c", s, "sh", index).Run()
	}
	defer func() { _ = script(indexCleanScript) }()
	if err := script(indexCopyScript); err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, indexRefreshTimeout)
	defer cancel()
	// No hooks: the daemon's status and diff run none either. Exit code 1
	// says that some files are modified; the others are still refreshed.
	cmd := d.agentCommand(rctx, top, map[string]string{"GIT_INDEX_FILE": index + ".agenthold"},
		"git", "-c", "core.hooksPath=/dev/null", "update-index", "-q", "--refresh")
	if err := cmd.Run(); err != nil && exitCode(err) != 1 {
		return err
	}
	if err := rctx.Err(); err != nil {
		return err
	}
	return script(indexSwapScript)
}

// agentCommand prepares a command run as the agent account in dir, with the
// environment of the daemon's git commands. Ending ctx kills its process group.
func (d *Daemon) agentCommand(ctx context.Context, dir string, env map[string]string, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	extra := map[string]string{
		"GIT_TERMINAL_PROMPT": "0",
		"GIT_ALLOW_PROTOCOL":  gitAllowProtocol,
		"GIT_OPTIONAL_LOCKS":  "0",
		"LC_ALL":              "C",
	}
	for k, v := range env {
		extra[k] = v
	}
	cmd.Env = d.env(extra, d.shell()[0])
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if d.acct.switchTo {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(d.acct.uid), Gid: uint32(d.acct.gid)}
	}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = time.Second
	return cmd
}

// newWorkTree is repoReply for a work tree just checked out.
func (d *Daemon) newWorkTree(ctx context.Context, top, output string) (tunnel.GitReply, error) {
	d.refreshIndexLater(top)
	return d.repoReply(ctx, top, output)
}
