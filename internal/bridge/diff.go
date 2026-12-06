// Pi diff behavior adapted under the MIT license; see third_party/pi/LICENSE.
package bridge

import (
	"fmt"
	"strconv"
	"strings"
)

type diffLine struct {
	kind byte
	text string
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// Myers shortest-edit-path with common edges removed and jsdiff's removal-first display order.
func lineDiff(a, b []string) []diffLine {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	left, right := a[prefix:len(a)-suffix], b[prefix:len(b)-suffix]
	n, m := len(left), len(right)
	ops := []diffLine{}
	for _, v := range a[:prefix] {
		ops = append(ops, diffLine{' ', v})
	}
	seen := map[string]bool{}
	for _, line := range left {
		seen[line] = true
	}
	common := false
	for _, line := range right {
		if seen[line] {
			common = true
			break
		}
	}
	if !common {
		for _, line := range left {
			ops = append(ops, diffLine{'-', line})
		}
		for _, line := range right {
			ops = append(ops, diffLine{'+', line})
		}
		for _, line := range a[len(a)-suffix:] {
			ops = append(ops, diffLine{' ', line})
		}
		return ops
	}
	v := map[int]int{1: 0}
	trace := []map[int]int{}
	done := false
	endD := 0
	for d := 0; d <= n+m && !done; d++ {
		copyV := map[int]int{}
		for k, x := range v {
			copyV[k] = x
		}
		trace = append(trace, copyV)
		for k := -d; k <= d; k += 2 {
			x := 0
			if k == -d || k != d && v[k-1] < v[k+1] {
				x = v[k+1]
			} else {
				x = v[k-1] + 1
			}
			y := x - k
			for x < n && y < m && left[x] == right[y] {
				x++
				y++
			}
			v[k] = x
			if x >= n && y >= m {
				done = true
				endD = d
				break
			}
		}
	}
	x, y := n, m
	middle := []diffLine{}
	for d := endD; d >= 0; d-- {
		old := trace[d]
		k := x - y
		prevK := k - 1
		if k == -d || k != d && old[k-1] < old[k+1] {
			prevK = k + 1
		}
		px := old[prevK]
		py := px - prevK
		for x > px && y > py {
			x--
			y--
			middle = append(middle, diffLine{' ', left[x]})
		}
		if d == 0 {
			break
		}
		if x == px {
			y--
			middle = append(middle, diffLine{'+', right[y]})
		} else {
			x--
			middle = append(middle, diffLine{'-', left[x]})
		}
	}
	for i := len(middle) - 1; i >= 0; i-- {
		ops = append(ops, middle[i])
	}
	for _, s := range a[len(a)-suffix:] {
		ops = append(ops, diffLine{' ', s})
	}
	// Canonicalize each adjacent change run: deletions before insertions.
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		j := i
		for j < len(ops) && ops[j].kind != ' ' {
			j++
		}
		run := append([]diffLine{}, ops[i:j]...)
		k := i
		for _, kind := range []byte{'-', '+'} {
			for _, o := range run {
				if o.kind == kind {
					ops[k] = o
					k++
				}
			}
		}
		i = j
	}
	return ops
}

type EditDetails struct {
	Diff             string `json:"diff"`
	Patch            string `json:"patch"`
	FirstChangedLine int    `json:"firstChangedLine,omitempty"`
}

func makeDiffWindow(path, old, newText string, width, oldStartLine, newStartLine int) EditDetails {
	ops := lineDiff(splitDiffLines(old), splitDiffLines(newText))
	display := []string{}
	oldLine, newLine := oldStartLine, newStartLine
	first := 0
	for i := 0; i < len(ops); {
		if ops[i].kind != ' ' {
			if first == 0 {
				first = newLine
			}
			num := oldLine
			if ops[i].kind == '+' {
				num = newLine
				newLine++
			} else {
				oldLine++
			}
			display = append(display, fmt.Sprintf("%c%*d %s", ops[i].kind, width, num, strings.TrimSuffix(ops[i].text, "\n")))
			i++
			continue
		}
		j := i
		for j < len(ops) && ops[j].kind == ' ' {
			j++
		}
		leading := i > 0
		trailing := j < len(ops)
		length := j - i
		for k := 0; k < length; {
			show := leading && k < 4 || trailing && k >= length-4
			if show {
				display = append(display, fmt.Sprintf(" %*d %s", width, oldLine, strings.TrimSuffix(ops[i+k].text, "\n")))
				oldLine++
				newLine++
				k++
			} else {
				end := length
				if trailing {
					end = max(k, length-4)
				}
				if end == k {
					end++
				}
				if leading || trailing {
					display = append(display, " "+strings.Repeat(" ", width)+" ...")
				}
				oldLine += end - k
				newLine += end - k
				k = end
			}
		}
		i = j
	}
	var patch strings.Builder
	fmt.Fprintf(&patch, "--- %s\n+++ %s\n", path, path)
	oldPos, newPos := oldStartLine, newStartLine
	for i := 0; i < len(ops); {
		change := i
		for change < len(ops) && ops[change].kind == ' ' {
			change++
		}
		if change == len(ops) {
			break
		}
		start := max(i, change-4)
		for ; i < start; i++ {
			oldPos++
			newPos++
		}
		end := change
		last := change
		for end < len(ops) {
			if ops[end].kind != ' ' {
				last = end
			}
			end++
			if end-last > 4 {
				next := end
				for next < len(ops) && ops[next].kind == ' ' {
					next++
				}
				if next-end > 3 || next == len(ops) {
					break
				}
			}
		}
		end = min(len(ops), last+5)
		oc, nc := 0, 0
		for _, o := range ops[start:end] {
			if o.kind != '+' {
				oc++
			}
			if o.kind != '-' {
				nc++
			}
		}
		os, ns := oldPos, newPos
		if oc == 0 {
			os--
		}
		if nc == 0 {
			ns--
		}
		fmt.Fprintf(&patch, "@@ -%d,%d +%d,%d @@\n", os, oc, ns, nc)
		for _, o := range ops[start:end] {
			patch.WriteByte(o.kind)
			patch.WriteString(o.text)
			if !strings.HasSuffix(o.text, "\n") {
				patch.WriteString("\n\\ No newline at end of file\n")
			}
			if o.kind != '+' {
				oldPos++
			}
			if o.kind != '-' {
				newPos++
			}
		}
		i = end
	}
	return EditDetails{strings.Join(display, "\n"), patch.String(), first}
}

type diffWindow struct{ oldStart, oldEnd, oldLine, newStart, newEnd, newLine int }

func lineStartBefore(text string, offset int) int {
	if offset == 0 {
		return 0
	}
	return strings.LastIndexByte(text[:offset], '\n') + 1
}
func diffWindows(base string, reps []replacement) []diffWindow {
	windows := []diffWindow{}
	offsetDelta, lineDelta, cursorOffset, cursorLine := 0, 0, 0, 0
	for _, r := range reps {
		matchEnd := r.Index + r.Length
		start := lineStartBefore(base, r.Index)
		for i := 0; i < 32 && start > 0; i++ {
			start = lineStartBefore(base, start-1)
		}
		end := matchEnd
		for i := 0; i <= 32 && end < len(base); i++ {
			from := end
			if i == 0 {
				from = max(matchEnd-1, r.Index)
			}
			next := strings.IndexByte(base[from:], '\n')
			if next < 0 {
				end = len(base)
			} else {
				end = from + next + 1
			}
		}
		delta := len(r.Text) - r.Length
		lines := strings.Count(r.Text, "\n") - strings.Count(base[r.Index:matchEnd], "\n")
		if len(windows) > 0 && start <= windows[len(windows)-1].oldEnd {
			w := &windows[len(windows)-1]
			w.oldEnd = max(w.oldEnd, end)
			w.newEnd = w.oldEnd + offsetDelta + delta
		} else {
			cursorLine += strings.Count(base[cursorOffset:start], "\n")
			cursorOffset = start
			windows = append(windows, diffWindow{start, end, cursorLine, start + offsetDelta, end + offsetDelta + delta, cursorLine + lineDelta})
		}
		offsetDelta += delta
		lineDelta += lines
	}
	return windows
}
func makeEditDiff(path, old, newText string, reps []replacement) EditDetails {
	width := len(strconv.Itoa(max(strings.Count(old, "\n"), strings.Count(newText, "\n")) + 1))
	skip := " " + strings.Repeat(" ", width) + " ..."
	display := []string{}
	var patch strings.Builder
	fmt.Fprintf(&patch, "--- %s\n+++ %s\n", path, path)
	first := 0
	for _, w := range diffWindows(old, reps) {
		d := makeDiffWindow(path, old[w.oldStart:w.oldEnd], newText[w.newStart:w.newEnd], width, w.oldLine+1, w.newLine+1)
		if first == 0 {
			first = d.FirstChangedLine
		}
		lines := strings.Split(d.Diff, "\n")
		if len(display) > 0 && len(lines) > 0 && display[len(display)-1] == skip && lines[0] == skip {
			lines = lines[1:]
		}
		display = append(display, lines...)
		parts := strings.SplitN(d.Patch, "\n", 3)
		if len(parts) == 3 {
			patch.WriteString(parts[2])
		}
	}
	return EditDetails{strings.Join(display, "\n"), patch.String(), first}
}
