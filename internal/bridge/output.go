package bridge

import (
	"bytes"
	"fmt"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"
)

const structuredOutputBytes = 1024 * 1024

type commandOutput struct {
	mu                                              sync.Mutex
	root                                            *os.Root
	workspace                                       string
	decoder                                         *transform.Writer
	raw                                             bytes.Buffer
	head                                            []byte
	tail                                            string
	tailAtBoundary                                  bool
	first                                           bool
	totalBytes, totalLines, newlines, lastLineBytes int
	file                                            *os.File
	fileRel, filePath, fileError                    string
	finished                                        bool
}
type decodedOutput struct{ o *commandOutput }

func (d decodedOutput) Write(b []byte) (int, error) {
	o := d.o
	s := string(b)
	if o.first && s != "" {
		s = strings.TrimPrefix(s, "\ufeff")
		o.first = false
	}
	o.totalBytes += len(s)
	o.tail += s
	if len(o.tail) > piMaxBytes*4 {
		start := len(o.tail) - piMaxBytes*2
		next := utf8Tail(o.tail, piMaxBytes*2)
		start = len(o.tail) - len(next)
		o.tailAtBoundary = start == 0 && o.tailAtBoundary || start > 0 && o.tail[start-1] == '\n'
		o.tail = next
	}
	o.newlines += strings.Count(s, "\n")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		o.lastLineBytes = len(s) - i - 1
	} else {
		o.lastLineBytes += len(s)
	}
	o.totalLines = o.newlines
	if o.lastLineBytes > 0 {
		o.totalLines++
	}
	return len(b), nil
}
func newCommandOutput(root *os.Root, workspace string) *commandOutput {
	o := &commandOutput{root: root, workspace: workspace, first: true, tailAtBoundary: true}
	o.decoder = transform.NewWriter(decodedOutput{o}, unicode.UTF8.NewDecoder())
	return o
}
func (o *commandOutput) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(b)
	if len(o.head) < structuredOutputBytes {
		o.head = append(o.head, b[:min(n, structuredOutputBytes-len(o.head))]...)
	}
	_, _ = o.decoder.Write(b)
	if o.file != nil {
		if _, err := o.file.Write(b); err != nil {
			o.failFile(err)
		}
	} else if o.fileError == "" {
		o.raw.Write(b)
		if o.totalBytes > piMaxBytes || o.totalLines > piMaxLines {
			o.spill()
		}
	}
	return n, nil
}
func (o *commandOutput) spill() {
	if err := o.root.MkdirAll(".pi-output", 0700); err != nil {
		o.failFile(err)
		return
	}
	o.fileRel = filepath.Join(".pi-output", "pi-bash-"+randomToken()+".log")
	f, err := o.root.OpenFile(o.fileRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		o.failFile(err)
		return
	}
	o.file = f
	o.filePath = filepath.Join(o.workspace, o.fileRel)
	if _, err = f.Write(o.raw.Bytes()); err != nil {
		o.failFile(err)
	}
	o.raw.Reset()
}
func (o *commandOutput) failFile(err error) {
	o.fileError = err.Error()
	if o.file != nil {
		_ = o.file.Close()
		o.file = nil
	}
	if o.fileRel != "" {
		_ = o.root.Remove(o.fileRel)
	}
	o.filePath = ""
	o.raw.Reset()
}
func (o *commandOutput) finish() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finished {
		return
	}
	o.finished = true
	_ = o.decoder.Close()
	if o.file == nil && o.fileError == "" && (o.totalBytes > piMaxBytes || o.totalLines > piMaxLines) {
		o.spill()
	}
	if o.file != nil {
		if err := o.file.Close(); err != nil {
			o.failFile(err)
		}
	}
}
func (o *commandOutput) retained() string {
	s := o.tail
	if !o.tailAtBoundary {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		} else {
			s = ""
		}
	}
	if strings.TrimSpace(s) == "" {
		return o.tail
	}
	return s
}
func (o *commandOutput) modelOutput() (string, any) {
	t := truncateText(o.retained(), true)
	t.TotalBytes = o.totalBytes
	t.TotalLines = o.totalLines
	t.Truncated = o.totalBytes > piMaxBytes || o.totalLines > piMaxLines
	if t.Truncated && t.TruncatedBy == nil {
		reason := "lines"
		if o.totalBytes > piMaxBytes {
			reason = "bytes"
		}
		t.TruncatedBy = &reason
	}
	text := t.Content
	if text == "" {
		text = "(no output)"
	}
	if !t.Truncated {
		return text, nil
	}
	details := map[string]any{"truncation": t}
	full := "Full output: " + o.filePath
	if o.fileError != "" {
		full = "Could not save the full output: " + o.fileError
		details["fullOutputError"] = o.fileError
	} else {
		details["fullOutputPath"] = o.filePath
	}
	start, end := t.TotalLines-t.OutputLines+1, t.TotalLines
	if t.LastLinePartial {
		text += fmt.Sprintf("\n\n[Showing last %s of line %d (line is %s). %s]", sizeText(t.OutputBytes), start, sizeText(o.lastLineBytes), full)
	} else if t.TruncatedBy != nil && *t.TruncatedBy == "lines" {
		text += fmt.Sprintf("\n\n[Showing lines %d-%d of %d. %s]", start, end, t.TotalLines, full)
	} else {
		text += fmt.Sprintf("\n\n[Showing lines %d-%d of %d (%s limit). %s]", start, end, t.TotalLines, sizeText(piMaxBytes), full)
	}
	return text, details
}
func (o *commandOutput) fullOutput() (string, bool) {
	if o.fileError != "" {
		tail := utf8Tail(o.retained(), structuredOutputBytes)
		omitted := o.totalBytes - len(tail)
		if omitted > 0 {
			return fmt.Sprintf("[... %d bytes omitted ...]\n\n%s", omitted, tail), true
		}
		return tail, false
	}
	if o.filePath == "" {
		decoded, _ := unicode.UTF8.NewDecoder().Bytes(o.raw.Bytes())
		return strings.TrimPrefix(string(decoded), "\ufeff"), false
	}
	f, err := o.root.Open(o.fileRel)
	if err != nil {
		return o.retained(), true
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return o.retained(), true
	}
	if st.Size() <= structuredOutputBytes {
		b, _ := io.ReadAll(f)
		decoded, _ := unicode.UTF8.NewDecoder().Bytes(b)
		return strings.TrimPrefix(string(decoded), "\ufeff"), false
	}
	half := structuredOutputBytes / 2
	headBytes := o.head[:half]
	boundary := len(headBytes) - 1
	for boundary > 0 && !utf8.RuneStart(headBytes[boundary]) {
		boundary--
	}
	if !utf8.FullRune(headBytes[boundary:]) {
		headBytes = headBytes[:boundary]
	}
	decodedHead, _ := unicode.UTF8.NewDecoder().Bytes(headBytes)
	head := strings.TrimPrefix(string(decodedHead), "\ufeff")
	_, _ = f.Seek(-int64(half), io.SeekEnd)
	tail, _ := io.ReadAll(f)
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	decodedTail, _ := unicode.UTF8.NewDecoder().Bytes(tail)
	return fmt.Sprintf("%s\n\n[... %d bytes omitted ...]\n\n%s", head, st.Size()-structuredOutputBytes, string(decodedTail)), true
}
