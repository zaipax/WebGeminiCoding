package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxBatchWriteFiles = 100

type BatchWriteFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type BatchWriteArgs struct {
	Workspace string           `json:"workspace"`
	Files     []BatchWriteFile `json:"files"`
}

type BatchWriteFileResult struct {
	Path    string `json:"path"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

type BatchWriteResult struct {
	Written int                    `json:"written"`
	Failed  int                    `json:"failed"`
	Results []BatchWriteFileResult `json:"results"`
}

func parseBatchWriteArgs(raw json.RawMessage) (BatchWriteArgs, error) {
	var in BatchWriteArgs
	if err := decodeToolArgs(raw, &in, "workspace"); err != nil {
		return in, err
	}
	if len(in.Files) == 0 || len(in.Files) > maxBatchWriteFiles {
		return in, fmt.Errorf("files must contain 1 to %d files", maxBatchWriteFiles)
	}
	// Check required strings explicitly: empty content is valid, missing/null is not.
	var fields struct {
		Files []json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return in, err
	}
	for i, file := range fields.Files {
		if err := decodeToolArgs(file, &in.Files[i], "path", "content"); err != nil {
			return in, fmt.Errorf("files[%d]: %w", i, err)
		}
	}
	return in, nil
}

func (a *App) batchWriteTool(ctx context.Context, in BatchWriteArgs) (*mcp.CallToolResult, error) {
	if len(in.Files) == 0 || len(in.Files) > maxBatchWriteFiles {
		return nil, fmt.Errorf("files must contain 1 to %d files", maxBatchWriteFiles)
	}
	if _, err := a.workspace(in.Workspace, "write"); err != nil {
		return nil, err
	}
	out := BatchWriteResult{Results: make([]BatchWriteFileResult, 0, len(in.Files))}
	var failures []string
	for _, file := range in.Files {
		result := BatchWriteFileResult{Path: file.Path}
		var err error
		if ctx.Err() != nil {
			err = errors.New("Not attempted: operation aborted")
		} else {
			_, err = a.writeFile(WriteArgs{Workspace: in.Workspace, Path: file.Path, Content: file.Content})
		}
		if err != nil {
			result.Error = err.Error()
			out.Failed++
			failures = append(failures, fmt.Sprintf("%s: %s", file.Path, err))
		} else {
			result.Success = true
			out.Written++
		}
		out.Results = append(out.Results, result)
	}
	text := fmt.Sprintf("Batch write: %d succeeded, %d failed. See structuredContent.results for each file.", out.Written, out.Failed)
	if out.Failed > 0 {
		text += " Successful writes were not rolled back.\n" + strings.Join(failures, "\n")
	}
	r := textResult(text)
	r.IsError = out.Failed > 0
	r.StructuredContent = out
	return r, nil
}
