// Pi read behavior adapted under the MIT license; see third_party/pi/LICENSE.
package bridge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

type ReadArgs struct {
	Workspace string   `json:"workspace" jsonschema:"Configured workspace name."`
	Path      string   `json:"path" jsonschema:"Path to the file to read (relative or absolute)."`
	Offset    *float64 `json:"offset,omitempty" jsonschema:"Line number to start reading from (1-indexed)."`
	Limit     *float64 `json:"limit,omitempty" jsonschema:"Maximum number of lines to read."`
}

func (a *App) readTool(ctx context.Context, in ReadArgs) (*mcp.CallToolResult, error) {
	w, err := a.workspace(in.Workspace, "read")
	if err != nil {
		return nil, err
	}
	r, p, err := openWorkspace(w, in.Path)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	f, err := r.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		am := amPmPath.ReplaceAllString(p, "\u202f$1.")
		nfd := norm.NFD.String(p)
		curly := strings.ReplaceAll(p, "'", "’")
		for _, candidate := range []string{am, nfd, curly, strings.ReplaceAll(nfd, "'", "’")} {
			if candidate == p {
				continue
			}
			if candidateFile, e := r.Open(candidate); e == nil {
				f = candidateFile
				err = nil
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("Cannot read %s: not a regular file. Use bash to list directories.", in.Path)
	}
	probe := make([]byte, 4100)
	n, _ := f.Read(probe)
	if _, err = f.Seek(0, 0); err != nil {
		return nil, err
	}
	if mime := imageMime(probe[:n]); mime != "" {
		return readImage(f, mime)
	}
	startValue := 0.0
	if in.Offset != nil && *in.Offset != 0 {
		startValue = math.Max(0, *in.Offset-1)
	}
	if math.IsNaN(startValue) || math.IsInf(startValue, 0) {
		return nil, fmt.Errorf("Invalid offset")
	}
	var total, firstBytes int
	var trunc Truncation
	streamable := startValue == math.Trunc(startValue) && (in.Limit == nil || *in.Limit >= 0 && *in.Limit == math.Trunc(*in.Limit))
	if streamable {
		start := int(startValue)
		end := math.Inf(1)
		if in.Limit != nil {
			end = startValue + *in.Limit
		}
		reader := bufio.NewReaderSize(transform.NewReader(io.LimitReader(f, st.Size()), unicode.UTF8.NewDecoder()), 64*1024)
		stored := []string{}
		storedBytes, selectedBytes, selectedLines := 0, 0, 0
		lastEmpty := true
		keep := true
		var line strings.Builder
		lineBytes := 0
		lineIndex := 0
		for {
			if err = ctx.Err(); err != nil {
				return nil, fmt.Errorf("Operation aborted")
			}
			part, e := reader.ReadSlice('\n')
			hasLF := len(part) > 0 && part[len(part)-1] == '\n'
			if hasLF {
				part = part[:len(part)-1]
			}
			isSelected := lineIndex >= start && float64(lineIndex) < end
			if isSelected {
				lineBytes += len(part)
				remaining := piMaxBytes + 4 - line.Len()
				if !keep {
					remaining = 0
				}
				if remaining > 0 {
					line.Write(part[:min(len(part), remaining)])
				}
			}
			if e == bufio.ErrBufferFull {
				continue
			}
			if isSelected {
				if selectedLines == 0 {
					firstBytes = lineBytes
				}
				if selectedLines > 0 {
					selectedBytes++
				}
				selectedBytes += lineBytes
				selectedLines++
				lastEmpty = lineBytes == 0
				if keep {
					if len(stored) > piMaxLines || storedBytes > piMaxBytes {
						keep = false
					}
					v := strings.ToValidUTF8(line.String(), "�")
					stored = append(stored, v)
					storedBytes += len(v) + 1
				}
			}
			lineIndex++
			line.Reset()
			lineBytes = 0
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, e
			}
		}
		total = lineIndex
		trunc = truncateText(strings.Join(stored, "\n"), false)
		trunc.TotalBytes = selectedBytes
		trunc.TotalLines = selectedLines
		if selectedBytes == 0 {
			trunc.TotalLines = 0
		} else if lastEmpty {
			trunc.TotalLines--
		}
		if firstBytes > piMaxBytes {
			v := "bytes"
			trunc.Truncated = true
			trunc.TruncatedBy = &v
			trunc.FirstLineExceedsLimit = true
			trunc.Content = ""
			trunc.OutputLines = 0
			trunc.OutputBytes = 0
		}
	} else {
		b, e := io.ReadAll(io.LimitReader(f, st.Size()))
		if e != nil {
			return nil, e
		}
		decoded, _ := unicode.UTF8.NewDecoder().Bytes(b)
		all := strings.Split(string(decoded), "\n")
		total = len(all)
		start := int(math.Min(startValue, float64(total)))
		end := total
		if in.Limit != nil {
			v := math.Min(startValue+*in.Limit, float64(total))
			v = math.Trunc(v)
			if v < 0 {
				v = math.Max(float64(total)+v, 0)
			}
			end = min(int(v), total)
		}
		if end < start {
			end = start
		}
		trunc = truncateText(strings.Join(all[start:end], "\n"), false)
		if start < total {
			firstBytes = len(all[start])
		}
	}
	if startValue >= float64(total) {
		return nil, fmt.Errorf("Offset %g is beyond end of file (%d lines total)", *in.Offset, total)
	}
	startDisplay := startValue + 1
	out := trunc.Content
	var details any
	if trunc.FirstLineExceedsLimit {
		out = fmt.Sprintf("[Line %g is %s, exceeds %s limit. Use bash: sed -n '%gp' %s | head -c %d]", startDisplay, sizeText(firstBytes), sizeText(piMaxBytes), startDisplay, in.Path, piMaxBytes)
		details = map[string]any{"truncation": trunc}
	} else if trunc.Truncated {
		end := startDisplay + float64(trunc.OutputLines) - 1
		extra := ""
		if trunc.TruncatedBy != nil && *trunc.TruncatedBy == "bytes" {
			extra = " (" + sizeText(piMaxBytes) + " limit)"
		}
		out += fmt.Sprintf("\n\n[Showing lines %g-%g of %d%s. Use offset=%g to continue.]", startDisplay, end, total, extra, end+1)
		details = map[string]any{"truncation": trunc}
	} else if in.Limit != nil {
		limited := math.Min(startValue+*in.Limit, float64(total)) - startValue
		if startValue+limited < float64(total) {
			out += fmt.Sprintf("\n\n[%g more lines in file. Use offset=%g to continue.]", float64(total)-startValue-limited, startValue+limited+1)
		}
	}
	result := textResult(out)
	result.StructuredContent = map[string]any{"result": out}
	setDetails(result, details)
	return result, nil
}

var amPmPath = regexp.MustCompile(`(?i) (AM|PM)\.`)
