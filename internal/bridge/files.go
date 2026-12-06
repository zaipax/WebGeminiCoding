package bridge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

func (a *App) workspace(name, permission string) (Workspace, error) {
	cfg := a.Store.Config()
	names := make([]string, 0, len(cfg.Workspaces))
	for _, w := range cfg.Workspaces {
		names = append(names, w.Name)
		if w.Name != name {
			continue
		}
		if permission == "read" && !w.Read || permission == "write" && !w.Write || permission == "bash" && (w.Bash != BashApprove && w.Bash != BashAllow || !w.Read || !w.Write) {
			return Workspace{}, fmt.Errorf("Workspace %q does not allow %s", name, permission)
		}
		return w, nil
	}
	return Workspace{}, fmt.Errorf("Unknown workspace %q. Available workspaces: %s", name, strings.Join(names, ", "))
}

// Match Pi's path inputs, then enforce the selected workspace with os.Root.
func openWorkspace(w Workspace, path string) (*os.Root, string, error) {
	if strings.HasPrefix(path, "@") {
		path = path[1:]
	}
	path = strings.Map(func(r rune) rune {
		if r == '\u00a0' || r == '\u202f' || r == '\u205f' || r == '\u3000' || r >= '\u2000' && r <= '\u200a' {
			return ' '
		}
		return r
	}, path)
	if strings.HasPrefix(path, "file://") {
		u, e := url.Parse(path)
		if e != nil {
			return nil, "", e
		}
		path = u.Path
		if runtime.GOOS == "windows" {
			if u.Host != "" && u.Host != "localhost" {
				path = `\\` + u.Host + filepath.FromSlash(path)
			} else if len(path) > 2 && path[0] == '/' && path[2] == ':' {
				path = path[1:]
			}
		} else if u.Host != "" && u.Host != "localhost" {
			return nil, "", errors.New("File URL host must be empty or localhost")
		}
	}
	if runtime.GOOS == "windows" && !strings.Contains(path, `\`) {
		if m := windowsShellPath.FindStringSubmatch(path); m != nil {
			path = strings.ToUpper(m[1]) + `:\` + strings.ReplaceAll(m[2], "/", `\`)
		}
	}
	if path == "~" || strings.HasPrefix(path, "~/") || runtime.GOOS == "windows" && strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, "", err
		}
		path = filepath.Join(home, strings.TrimLeft(path[1:], `/\`))
	}
	if path == "" {
		path = "."
	}
	if runtime.GOOS == "windows" {
		if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
			return nil, "", errors.New("Windows device paths are not allowed")
		}
		if strings.Contains(strings.TrimPrefix(path, filepath.VolumeName(path)), ":") {
			return nil, "", errors.New("Windows alternate data streams are not allowed")
		}
	} else if strings.ContainsAny(path, `\:`) {
		return nil, "", errors.New("Invalid path for this platform")
	}
	var rel string
	var err error
	if filepath.IsAbs(path) {
		rel, err = filepath.Rel(w.Path, filepath.Clean(path))
	} else {
		if filepath.VolumeName(path) != "" {
			return nil, "", errors.New("Drive-relative paths are not allowed")
		}
		rel = filepath.Clean(path)
	}
	if err != nil || !filepath.IsLocal(rel) {
		return nil, "", errors.New("Path is outside the selected workspace")
	}
	r, err := os.OpenRoot(w.Path)
	return r, rel, err
}

var windowsShellPath = regexp.MustCompile(`(?i)^/(?:mnt/|cygdrive/)?([a-z])(?:/(.*))?$`)

func atomicWrite(r *os.Root, p string, b []byte) error {
	mode := fs.FileMode(0644)
	st, err := r.Lstat(p)
	if err == nil {
		if !st.Mode().IsRegular() {
			return errors.New("Write target must be a regular file, not a symlink or device")
		}
		mode = st.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = r.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(p), ".webgemini-"+randomToken())
	f, err := r.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer r.Remove(tmp)
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return r.Rename(tmp, p)
}

type WriteArgs struct {
	Workspace string `json:"workspace" jsonschema:"Configured workspace name."`
	Path      string `json:"path" jsonschema:"Path to the file to write (relative or absolute)."`
	Content   string `json:"content" jsonschema:"Content to write to the file."`
}

func (a *App) writeFile(in WriteArgs) (string, error) {
	a.fileMu.Lock()
	defer a.fileMu.Unlock()
	w, err := a.workspace(in.Workspace, "write")
	if err != nil {
		return "", err
	}
	r, p, err := openWorkspace(w, in.Path)
	if err != nil {
		return "", err
	}
	defer r.Close()
	if err = atomicWrite(r, p, []byte(in.Content)); err != nil {
		return "", err
	}
	return "Successfully wrote to " + in.Path, nil
}
func (a *App) readFile(in ReadArgs) (string, error) {
	r, err := a.readTool(context.Background(), in)
	if err != nil {
		return "", err
	}
	return resultText(r), nil
}
func (a *App) editFile(in EditArgs) (string, error) {
	r, err := a.editTool(context.Background(), in)
	if err != nil {
		return "", err
	}
	return resultText(r), nil
}

// Legacy diagnostic/tunnel logs remain bounded separately from Pi tool output.
const maxOutput = 64 * 1024

func clip(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	return strings.ToValidUTF8(s[:maxOutput], "�") + "\n[输出已截断]"
}
