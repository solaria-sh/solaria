package claudecode

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// write writes an agent's files under root, replacing each skill folder
// it owns as a whole so a file removed from a skill goes too.
func write(root string, r *rendered) error {
	for _, own := range r.owns {
		if strings.HasSuffix(own, "/") {
			if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(own))); err != nil {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.files)) {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, r.files[name], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// remove deletes what an agent owned under root. Missing files are fine:
// someone deleted them already.
func remove(root string, owns []string) error {
	for _, own := range owns {
		if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(own))); err != nil {
			return err
		}
	}
	// An agents or skills folder apply created and left empty goes too.
	for _, dir := range []string{"agents", "skills"} {
		_ = os.Remove(filepath.Join(root, dir))
	}
	return nil
}

// readOwned reads what an agent owns under root as it is now, keyed like
// rendered.files. ok is false when the agent file is gone.
func readOwned(root string, owns []string) (files map[string][]byte, ok bool, err error) {
	files = map[string][]byte{}
	for _, own := range owns {
		full := filepath.Join(root, filepath.FromSlash(own))
		if !strings.HasSuffix(own, "/") {
			b, err := os.ReadFile(full)
			if errors.Is(err, fs.ErrNotExist) {
				if own == owns[0] {
					return nil, false, nil
				}
				continue
			}
			if err != nil {
				return nil, false, err
			}
			files[own] = b
			continue
		}
		err := filepath.WalkDir(full, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(full, p)
			if err != nil {
				return err
			}
			// Files are hashed as apply wrote them, with LF line endings.
			files[path.Join(strings.TrimSuffix(own, "/"), filepath.ToSlash(rel))] = normalize(b)
			return nil
		})
		if err != nil {
			return nil, false, err
		}
	}
	return files, true, nil
}

// normalize turns CRLF into LF in text, as resolve.ReadText does for the
// skill files apply copies.
func normalize(b []byte) []byte {
	if slices.Contains(b, 0) {
		return b
	}
	return []byte(strings.ReplaceAll(string(b), "\r\n", "\n"))
}

// exists reports whether something is at path.
func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// gitExclude is the local exclude file of the repository a folder is in,
// and the folder's path from the repository's top, with forward slashes.
// ok is false when the folder isn't in a git repository or git isn't
// installed.
func gitExclude(dir string) (file, prefix string, ok bool) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel", "--git-path", "info/exclude").Output()
	if err != nil {
		return "", "", false
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 {
		return "", "", false
	}
	top, file := lines[0], lines[1]
	if !filepath.IsAbs(file) {
		file = filepath.Join(dir, file)
	}
	// git prints the top with symlinks resolved, as /private/tmp on macOS.
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", false
	}
	rel, err := filepath.Rel(top, resolved)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", "", false
	}
	if rel == "." {
		rel = ""
	}
	return file, filepath.ToSlash(rel), true
}

// excludeHeader heads the lines apply adds to a repository's exclude file.
const excludeHeader = "# Written by solaria apply for the claude-code provider. Each person applies their own."

// excludeLines are the exclude patterns for what an agent owns, under a
// .claude folder at prefix.
func excludeLines(prefix string, owns []string) []string {
	out := make([]string, len(owns))
	for i, own := range owns {
		out[i] = "/" + path.Join(prefix, ".claude", own)
		if strings.HasSuffix(own, "/") {
			out[i] += "/"
		}
	}
	return out
}

// editExclude adds and removes lines in an exclude file, keeping
// everything else as it is.
func editExclude(file string, add, drop []string) error {
	b, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	text := strings.TrimRight(string(b), "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	lines = slices.DeleteFunc(lines, func(l string) bool { return slices.Contains(drop, l) && !slices.Contains(add, l) })
	var missing []string
	for _, l := range add {
		if !slices.Contains(lines, l) && !slices.Contains(missing, l) {
			missing = append(missing, l)
		}
	}
	if len(missing) > 0 && !slices.Contains(lines, excludeHeader) {
		lines = append(lines, excludeHeader)
	}
	lines = append(lines, missing...)
	// The header goes when no line follows it.
	if n := len(lines); n > 0 && lines[n-1] == excludeHeader {
		lines = lines[:n-1]
	}
	out := strings.Join(lines, "\n")
	if out != "" {
		out += "\n"
	}
	if out == string(b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(out), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}
	return nil
}
