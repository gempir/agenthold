package sandboxd

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gempir/agenthold/internal/tunnel"
)

func (d *Daemon) homeRel(p string) (string, error) {
	rel, err := filepath.Rel(d.acct.home, d.resolve(p))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("%s must be inside the home directory", p)
	}
	return rel, nil
}

// ownIn gives a path inside root to the agent account (without following a
// final symlink, and through the root).
func (d *Daemon) ownIn(root *os.Root, name string) {
	if d.acct.switchTo {
		_ = root.Lchown(name, d.acct.uid, d.acct.gid)
	}
}

// mkdirAllIn creates rel and its missing parents inside root, owned by the
// agent account.
func (d *Daemon) mkdirAllIn(root *os.Root, rel string) error {
	cur := ""
	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		cur = path.Join(cur, part)
		fi, err := root.Lstat(cur)
		switch {
		case errors.Is(err, os.ErrNotExist):
			if err := root.Mkdir(cur, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			d.ownIn(root, cur)
		case err != nil:
			return err
		case !fi.IsDir():
			return fmt.Errorf("%s is not a directory", cur)
		}
	}
	return nil
}

func (d *Daemon) fsSymlink(st net.Conn, o tunnel.Open) error {
	rel, err := d.homeRel(o.Path)
	if err != nil {
		return err
	}
	if o.Target == "" {
		return errors.New("fs.symlink: a target is required")
	}
	home, err := os.OpenRoot(d.acct.home)
	if err != nil {
		return err
	}
	defer home.Close()
	if fi, err := home.Lstat(rel); err == nil && fi.IsDir() {
		return fmt.Errorf("%s is a directory", o.Path)
	}
	tmp := filepath.Join(filepath.Dir(rel), ".agenthold-link-"+filepath.Base(rel))
	_ = home.Remove(tmp)
	if err := home.Symlink(o.Target, tmp); err != nil {
		return err
	}
	d.ownIn(home, tmp)
	if err := home.Rename(tmp, rel); err != nil {
		_ = home.Remove(tmp)
		return err
	}
	return tunnel.WriteJSON(st, tunnel.OK{OK: true})
}
