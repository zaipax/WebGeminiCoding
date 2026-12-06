// Pi behavior adapted under the MIT license; see third_party/pi/LICENSE.
package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/unicode/norm"
)

type Edit struct {
	OldText string `json:"oldText"`
	NewText string `json:"newText"`
}
type EditArgs struct {
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
	Edits     []Edit `json:"edits"`
}
type replacement struct {
	Index, Length, EditIndex int
	Text                     string
}

func normalizeLF(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}
func fuzzyNormalize(s string) string {
	lines := strings.Split(norm.NFKC.String(s), "\n")
	for i := range lines {
		lines[i] = strings.TrimRightFunc(lines[i], func(r rune) bool { return r != '\u0085' && unicode.IsSpace(r) || r == '\ufeff' })
	}
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u2018', '\u2019', '\u201a', '\u201b':
			return '\''
		case '\u201c', '\u201d', '\u201e', '\u201f':
			return '"'
		case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212':
			return '-'
		case '\u00a0', '\u202f', '\u205f', '\u3000':
			return ' '
		}
		if r >= '\u2002' && r <= '\u200a' {
			return ' '
		}
		return r
	}, strings.Join(lines, "\n"))
}
func findEdit(content, old string) (int, int, bool) {
	if i := strings.Index(content, old); i >= 0 {
		return i, len(old), false
	}
	f, o := fuzzyNormalize(content), fuzzyNormalize(old)
	index := strings.Index(f, o)
	if index < 0 {
		return -1, 0, false
	}
	return index, len(o), true
}

func fuzzyOccurrences(content, old string) int {
	content = fuzzyNormalize(content)
	old = fuzzyNormalize(old)
	if old != "" {
		return strings.Count(content, old)
	}
	units := 0
	for _, r := range content {
		units++
		if r > 0xffff {
			units++
		}
	}
	return units - 1
}
func applyReplacements(s string, reps []replacement) string {
	for i := len(reps) - 1; i >= 0; i-- {
		r := reps[i]
		s = s[:r.Index] + r.Text + s[r.Index+r.Length:]
	}
	return s
}

type lineSpan struct{ start, end int }

func lineSpans(s string) []lineSpan {
	out := []lineSpan{}
	for start := 0; start < len(s); {
		end := strings.IndexByte(s[start:], '\n')
		if end < 0 {
			end = len(s)
		} else {
			end = start + end + 1
		}
		out = append(out, lineSpan{start, end})
		start = end
	}
	return out
}
func touchedLines(lines []lineSpan, r replacement) (int, int, error) {
	for i, l := range lines {
		if r.Index >= l.start && r.Index < l.end {
			end := i
			for end < len(lines) && lines[end].end < r.Index+r.Length {
				end++
			}
			if end >= len(lines) {
				break
			}
			return i, end + 1, nil
		}
	}
	return 0, 0, errors.New("Replacement range is outside the base content.")
}
func widenFuzzy(original, base string, reps []replacement) ([]replacement, error) {
	o, b := lineSpans(original), lineSpans(base)
	if len(o) != len(b) {
		return nil, errors.New("Cannot preserve unchanged lines because the base content has a different line count.")
	}
	type group struct {
		start, end int
		reps       []replacement
	}
	groups := []group{}
	for _, r := range reps {
		s, e, err := touchedLines(b, r)
		if err != nil {
			return nil, err
		}
		if len(groups) > 0 && s < groups[len(groups)-1].end {
			g := &groups[len(groups)-1]
			g.end = max(g.end, e)
			g.reps = append(g.reps, r)
		} else {
			groups = append(groups, group{s, e, []replacement{r}})
		}
	}
	out := []replacement{}
	for _, g := range groups {
		offset := b[g.start].start
		local := append([]replacement{}, g.reps...)
		for i := range local {
			local[i].Index -= offset
		}
		out = append(out, replacement{Index: o[g.start].start, Length: o[g.end-1].end - o[g.start].start, Text: applyReplacements(base[offset:b[g.end-1].end], local)})
	}
	return out, nil
}
func applyEdits(content string, edits []Edit, path string) (string, []replacement, error) {
	if len(edits) == 0 {
		return "", nil, errors.New("Edit tool input is invalid. edits must contain at least one replacement.")
	}
	edits = append([]Edit{}, edits...)
	fuzzy := false
	for i := range edits {
		edits[i].OldText = normalizeLF(edits[i].OldText)
		edits[i].NewText = normalizeLF(edits[i].NewText)
		if edits[i].OldText == "" {
			if len(edits) == 1 {
				return "", nil, fmt.Errorf("oldText must not be empty in %s.", path)
			}
			return "", nil, fmt.Errorf("edits[%d].oldText must not be empty in %s.", i, path)
		}
		_, _, used := findEdit(content, edits[i].OldText)
		fuzzy = fuzzy || used
	}
	base := content
	if fuzzy {
		base = fuzzyNormalize(content)
	}
	reps := []replacement{}
	for i, e := range edits {
		index, length, _ := findEdit(base, e.OldText)
		if index < 0 {
			if len(edits) == 1 {
				return "", nil, fmt.Errorf("Could not find the exact text in %s. The old text must match exactly including all whitespace and newlines.", path)
			}
			return "", nil, fmt.Errorf("Could not find edits[%d] in %s. The oldText must match exactly including all whitespace and newlines.", i, path)
		}
		occurrences := fuzzyOccurrences(base, e.OldText)
		if occurrences > 1 {
			if len(edits) == 1 {
				return "", nil, fmt.Errorf("Found %d occurrences of the text in %s. The text must be unique. Please provide more context to make it unique.", occurrences, path)
			}
			return "", nil, fmt.Errorf("Found %d occurrences of edits[%d] in %s. Each oldText must be unique. Please provide more context to make it unique.", occurrences, i, path)
		}
		reps = append(reps, replacement{Index: index, Length: length, EditIndex: i, Text: e.NewText})
	}
	sort.SliceStable(reps, func(i, j int) bool { return reps[i].Index < reps[j].Index })
	for i := 1; i < len(reps); i++ {
		if reps[i-1].Index+reps[i-1].Length > reps[i].Index {
			return "", nil, fmt.Errorf("edits[%d] and edits[%d] overlap in %s. Merge them into one edit or target disjoint regions.", reps[i-1].EditIndex, reps[i].EditIndex, path)
		}
	}
	if fuzzy {
		var err error
		reps, err = widenFuzzy(content, base, reps)
		if err != nil {
			return "", nil, err
		}
	}
	out := applyReplacements(content, reps)
	if out == content {
		if len(edits) == 1 {
			return "", nil, fmt.Errorf("No changes made to %s. The replacement produced identical content. This might indicate an issue with special characters or the text not existing as expected.", path)
		}
		return "", nil, fmt.Errorf("No changes made to %s. The replacements produced identical content.", path)
	}
	return out, reps, nil
}
func originalLineEnding(s string, offset int) string {
	i := strings.IndexByte(s[offset:], '\n')
	if i >= 0 {
		i += offset
	} else {
		i = strings.LastIndexByte(s[:min(offset+1, len(s))], '\n')
	}
	if i < 0 {
		if strings.Contains(s, "\r") {
			return "\r"
		}
		return "\n"
	}
	if i > 0 && s[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}
func restoreLineEndings(original string, reps []replacement) string {
	crlf, next := 0, strings.Index(original, "\r\n")
	toOriginal := func(offset int) int {
		for next >= 0 && next-crlf < offset {
			crlf++
			n := strings.Index(original[next+2:], "\r\n")
			if n < 0 {
				next = -1
			} else {
				next += n + 2
			}
		}
		return offset + crlf
	}
	var out strings.Builder
	endsCR := false
	push := func(s string) {
		if s == "" {
			return
		}
		if endsCR && s[0] == '\n' {
			out.WriteByte('\n')
		}
		out.WriteString(s)
		endsCR = s[len(s)-1] == '\r'
	}
	position := 0
	for _, r := range reps {
		start := toOriginal(r.Index)
		push(original[position:start])
		push(strings.ReplaceAll(r.Text, "\n", originalLineEnding(original, start)))
		position = toOriginal(r.Index + r.Length)
	}
	push(original[position:])
	return out.String()
}
func parseEditArgs(raw json.RawMessage) (EditArgs, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return EditArgs{}, err
	}
	var in EditArgs
	if err := json.Unmarshal(obj["workspace"], &in.Workspace); err != nil || string(obj["workspace"]) == "null" || in.Workspace == "" {
		return in, errors.New("workspace is required")
	}
	if err := json.Unmarshal(obj["path"], &in.Path); err != nil || string(obj["path"]) == "null" {
		return in, errors.New("path is required")
	}
	if v, ok := obj["edits"]; ok {
		var encoded string
		if json.Unmarshal(v, &encoded) == nil {
			v = json.RawMessage(encoded)
		}
		var entries []json.RawMessage
		if json.Unmarshal(v, &entries) != nil {
			var single map[string]json.RawMessage
			if json.Unmarshal(v, &single) != nil {
				return in, errors.New("edits must be an array of oldText/newText replacements")
			}
			entries = []json.RawMessage{v}
		}
		for _, entry := range entries {
			var fields map[string]json.RawMessage
			if json.Unmarshal(entry, &fields) != nil {
				return in, errors.New("Each edit must contain oldText and newText strings")
			}
			var e Edit
			old, okOld := fields["oldText"]
			newText, okNew := fields["newText"]
			if !okOld || !okNew || string(old) == "null" || string(newText) == "null" || json.Unmarshal(old, &e.OldText) != nil || json.Unmarshal(newText, &e.NewText) != nil {
				return in, errors.New("Each edit must contain oldText and newText strings")
			}
			in.Edits = append(in.Edits, e)
		}
	}
	old, o := obj["oldText"]
	newText, n := obj["newText"]
	if o && n && string(old) != "null" && string(newText) != "null" {
		var legacy Edit
		if json.Unmarshal(old, &legacy.OldText) == nil && json.Unmarshal(newText, &legacy.NewText) == nil {
			in.Edits = append(in.Edits, legacy)
		}
	}
	if len(in.Edits) == 0 {
		return in, errors.New("Edit tool input is invalid. edits must contain at least one replacement.")
	}
	return in, nil
}
func (a *App) editTool(ctx context.Context, in EditArgs) (*mcp.CallToolResult, error) {
	a.fileMu.Lock()
	defer a.fileMu.Unlock()
	w, err := a.workspace(in.Workspace, "write")
	if err != nil {
		return nil, err
	}
	if !w.Read {
		return nil, errors.New("edit requires read and write permission")
	}
	r, p, err := openWorkspace(w, in.Path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	st, err := r.Stat(p)
	if err != nil {
		return nil, fmt.Errorf("Could not edit file: %s. %w", in.Path, err)
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("Edit target must be a regular file")
	}
	b, err := r.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, errors.New("Operation aborted")
	}
	original := strings.ToValidUTF8(string(b), "�")
	bom := ""
	if strings.HasPrefix(original, "\ufeff") {
		bom = "\ufeff"
		original = strings.TrimPrefix(original, bom)
	}
	base := normalizeLF(original)
	updated, reps, err := applyEdits(base, in.Edits, in.Path)
	if err != nil {
		return nil, err
	}
	details := makeEditDiff(in.Path, base, updated, reps)
	final := updated
	if original != base {
		final = restoreLineEndings(original, reps)
	}
	if ctx.Err() != nil {
		return nil, errors.New("Operation aborted")
	}
	if err = atomicWrite(r, p, []byte(bom+final)); err != nil {
		return nil, err
	}
	result := textResult(fmt.Sprintf("Successfully replaced %d block(s) in %s.", len(in.Edits), in.Path))
	setDetails(result, details)
	return result, nil
}
