// Pi truncation behavior adapted under the MIT license; see third_party/pi/LICENSE.
package bridge

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Port of Pi truncate.ts, pinned in docs/pi-compatibility.md (MIT license).
const piMaxLines = 2000
const piMaxBytes = 50 * 1024

type Truncation struct {
	Content               string  `json:"content"`
	Truncated             bool    `json:"truncated"`
	TruncatedBy           *string `json:"truncatedBy"`
	TotalLines            int     `json:"totalLines"`
	TotalBytes            int     `json:"totalBytes"`
	OutputLines           int     `json:"outputLines"`
	OutputBytes           int     `json:"outputBytes"`
	LastLinePartial       bool    `json:"lastLinePartial"`
	FirstLineExceedsLimit bool    `json:"firstLineExceedsLimit"`
	MaxLines              int     `json:"maxLines"`
	MaxBytes              int     `json:"maxBytes"`
}

func splitCountedLines(s string) []string {
	if s == "" {
		return []string{}
	}
	lines := strings.Split(s, "\n")
	if strings.HasSuffix(s, "\n") {
		lines = lines[:len(lines)-1]
	}
	return lines
}
func sizeText(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1fKB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
}
func truncateText(s string, tail bool) Truncation {
	lines := splitCountedLines(s)
	t := Truncation{Content: s, TotalLines: len(lines), TotalBytes: len(s), OutputLines: len(lines), OutputBytes: len(s), MaxLines: piMaxLines, MaxBytes: piMaxBytes}
	if len(lines) <= piMaxLines && len(s) <= piMaxBytes {
		return t
	}
	t.Truncated = true
	reason := "lines"
	t.TruncatedBy = &reason
	t.Content = ""
	t.OutputLines = 0
	t.OutputBytes = 0
	if !tail && len(lines) > 0 && len(lines[0]) > piMaxBytes {
		reason = "bytes"
		t.FirstLineExceedsLimit = true
		return t
	}
	out := []string{}
	bytes := 0
	for n := 0; n < len(lines) && len(out) < piMaxLines; n++ {
		i := n
		if tail {
			i = len(lines) - 1 - n
		}
		line := lines[i]
		separator := 0
		if len(out) > 0 {
			separator = 1
		}
		if bytes+len(line)+separator > piMaxBytes {
			reason = "bytes"
			remaining := piMaxBytes - bytes - separator
			blank := true
			for _, v := range out {
				if strings.TrimSpace(v) != "" {
					blank = false
					break
				}
			}
			if tail && (len(out) == 0 || strings.TrimSpace(line) != "" && blank && remaining > 0) {
				piece := utf8Tail(line, max(remaining, 0))
				out = append([]string{piece}, out...)
				bytes += len(piece) + separator
				t.LastLinePartial = true
			}
			break
		}
		if tail {
			out = append([]string{line}, out...)
		} else {
			out = append(out, line)
		}
		bytes += len(line) + separator
	}
	if len(out) >= piMaxLines && bytes <= piMaxBytes {
		reason = "lines"
	}
	t.Content = strings.Join(out, "\n")
	t.OutputLines = len(out)
	t.OutputBytes = len(t.Content)
	return t
}
func utf8Tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	start := len(s) - n
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
func utf8Head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	end := n
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
