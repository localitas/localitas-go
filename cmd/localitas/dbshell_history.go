package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// historyLimit is how many entries the history keeps.
const historyLimit = 1000

// history is what was submitted, oldest first, kept in a file one entry
// per line, each a Go-quoted string so a statement of several lines stays
// one entry. Bubbles has no history of its own; this is dbshell's.
type history struct {
	path    string
	entries []string
	// pos is the entry Up and Down are on; len(entries) is the draft.
	pos   int
	draft string
}

// historyPath is ~/.localitas/sql_history.
func historyPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".localitas", "sql_history")
}

// loadHistory reads the history at path; a missing file is an empty one.
func loadHistory(path string) *history {
	h := &history{path: path}
	if f, err := os.Open(path); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
		for sc.Scan() {
			if entry, err := strconv.Unquote(sc.Text()); err == nil && entry != "" {
				h.entries = append(h.entries, entry)
			}
		}
	}
	if len(h.entries) > historyLimit {
		h.entries = h.entries[len(h.entries)-historyLimit:]
	}
	h.pos = len(h.entries)
	return h
}

// add appends entry, unless it repeats the last one, and saves the file.
func (h *history) add(entry string) error {
	entry = strings.TrimSpace(entry)
	if entry != "" && (len(h.entries) == 0 || h.entries[len(h.entries)-1] != entry) {
		h.entries = append(h.entries, entry)
		if len(h.entries) > historyLimit {
			h.entries = h.entries[len(h.entries)-historyLimit:]
		}
	}
	h.pos, h.draft = len(h.entries), ""
	return h.save()
}

func (h *history) save() error {
	if h.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	for _, e := range h.entries {
		b.WriteString(strconv.Quote(e))
		b.WriteByte('\n')
	}
	return os.WriteFile(h.path, []byte(b.String()), 0o600)
}

// prev is the entry before the one shown; current is what is typed, kept
// as the draft when leaving it.
func (h *history) prev(current string) (string, bool) {
	if h.pos == 0 {
		return "", false
	}
	if h.pos == len(h.entries) {
		h.draft = current
	}
	h.pos--
	return h.entries[h.pos], true
}

// next is the entry after the one shown, then the draft.
func (h *history) next() (string, bool) {
	if h.pos >= len(h.entries) {
		return "", false
	}
	h.pos++
	if h.pos == len(h.entries) {
		return h.draft, true
	}
	return h.entries[h.pos], true
}

// search is the newest entry before index before that holds query, as
// Ctrl-R finds it; before = len(entries) searches them all.
func (h *history) search(query string, before int) (int, bool) {
	if query == "" {
		return 0, false
	}
	for i := min(before, len(h.entries)) - 1; i >= 0; i-- {
		if strings.Contains(h.entries[i], query) {
			return i, true
		}
	}
	return 0, false
}
