package bridge

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ngrok's official standalone Windows download. Runtime files stay outside
// both the repository and any shared workspace, alongside the private config.
const ngrokWindowsDownload = "https://bin.ngrok.com/c/bNyj1mQVY4c/ngrok-v3-stable-windows-%s.zip"
const ngrokDownloadLimit = 64 << 20

func ensureNgrok(ctx context.Context, s *Store, progress io.Writer) (string, error) {
	c := s.Config()
	name := "ngrok"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	local := filepath.Join(s.Dir, "bin", name)
	candidates := []string{local, name}
	if c.Tunnel.Provider == "ngrok" && c.Tunnel.Executable != "" {
		candidates = append([]string{c.Tunnel.Executable}, candidates...)
	}
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		if !strings.EqualFold(filepath.Base(path), name) {
			continue
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(progress, "Using ngrok / 使用已有 ngrok: %s\n", path)
		return path, nil
	}
	if runtime.GOOS != "windows" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" && runtime.GOARCH != "386") {
		return "", errors.New("此平台请先安装 ngrok 并加入 PATH，自动下载支持 Windows")
	}
	fmt.Fprintln(progress, "Downloading ngrok / 未找到 ngrok，正在从官网下载……")
	client := &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || len(via) >= 10 {
			return errors.New("ngrok 下载重定向无效")
		}
		return nil
	}}
	if err := downloadNgrok(ctx, client, fmt.Sprintf(ngrokWindowsDownload, runtime.GOARCH), local); err != nil {
		return "", fmt.Errorf("下载 ngrok 失败，请检查网络后重试: %w", err)
	}
	return local, nil
}

func downloadNgrok(ctx context.Context, client *http.Client, source, destination string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载服务器返回 HTTP %d", resp.StatusCode)
	}
	if err = os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	archive, err := os.CreateTemp(filepath.Dir(destination), ".ngrok-download-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	n, copyErr := io.Copy(archive, io.LimitReader(resp.Body, ngrokDownloadLimit+1))
	closeErr := archive.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n > ngrokDownloadLimit {
		return errors.New("ngrok 下载包超过大小限制")
	}
	z, err := zip.OpenReader(archive.Name())
	if err != nil {
		return fmt.Errorf("ngrok 下载包不是有效 ZIP: %w", err)
	}
	defer z.Close()
	for _, entry := range z.File {
		// Extract only the expected root file; never follow archive paths.
		if entry.Name != "ngrok.exe" || !entry.Mode().IsRegular() {
			continue
		}
		if entry.UncompressedSize64 > ngrokDownloadLimit || entry.UncompressedSize64 == 0 {
			return errors.New("ngrok.exe 大小无效")
		}
		input, err := entry.Open()
		if err != nil {
			return err
		}
		defer input.Close()
		output, err := os.CreateTemp(filepath.Dir(destination), ".ngrok-install-*")
		if err != nil {
			return err
		}
		defer os.Remove(output.Name())
		err = output.Chmod(0700)
		if err == nil {
			n, err = io.Copy(output, io.LimitReader(input, ngrokDownloadLimit+1))
		}
		if err == nil && (n > ngrokDownloadLimit || n == 0) {
			err = errors.New("ngrok.exe 大小无效")
		}
		if err == nil {
			err = output.Sync()
		}
		closeErr := output.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		return os.Rename(output.Name(), destination)
	}
	return errors.New("ngrok 下载包中没有 ngrok.exe")
}
