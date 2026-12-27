package pluginmgr

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"eucli-search/internal/protocol"
)

const (
	maxArchiveBytes      = 64 * 1024 * 1024
	maxExtractedFileSize = 48 * 1024 * 1024
	maxArchiveEntries    = 512
)

func verifyArchiveIntegrity(data []byte, expectedSize int64, expectedSHA256 string) error {
	if expectedSize > 0 && int64(len(data)) != expectedSize {
		return fmt.Errorf("插件包字节数不匹配：期望 %d，实际 %d", expectedSize, len(data))
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	want := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if want != "" && actual != want {
		return fmt.Errorf("插件包 SHA-256 校验失败：期望 %s，实际 %s", want, actual)
	}
	return nil
}

func extractZipSafely(data []byte, destDir string) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("无法解压插件 ZIP 包: %w", err)
	}
	if len(reader.File) == 0 {
		return fmt.Errorf("插件 ZIP 包为空")
	}
	if len(reader.File) > maxArchiveEntries {
		return fmt.Errorf("插件 ZIP 包条目数超限（%d > %d）", len(reader.File), maxArchiveEntries)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	prefix := absDest + string(os.PathSeparator)
	for _, entry := range reader.File {
		if err := extractSingleZipEntry(entry, absDest, prefix); err != nil {
			return err
		}
	}
	return nil
}

func extractSingleZipEntry(entry *zip.File, absDest, destPrefix string) error {
	rawName := strings.TrimSuffix(entry.Name, "/")
	if rawName == "" {
		return nil
	}
	if err := protocol.ValidateSafeRelativePath(rawName); err != nil {
		return fmt.Errorf("拦截非法归档路径 %q: %w", entry.Name, err)
	}
	targetPath := filepath.Join(absDest, filepath.FromSlash(rawName))
	absTarget, err := filepath.Abs(targetPath)
	if err != nil || !strings.HasPrefix(absTarget, destPrefix) {
		return fmt.Errorf("拦截 ZipSlip 路径穿越 %q", entry.Name)
	}
	if entry.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("禁止插件归档包含符号链接 %q", entry.Name)
	}
	if entry.FileInfo().IsDir() {
		return os.MkdirAll(absTarget, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(absTarget), 0o755); err != nil {
		return err
	}
	rc, err := entry.Open()
	if err != nil {
		return fmt.Errorf("打开归档文件 %q 失败: %w", entry.Name, err)
	}
	defer func() { _ = rc.Close() }()

	mode := entry.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	if strings.HasPrefix(rawName, "bin/") {
		mode |= 0o755
	}
	out, err := os.OpenFile(absTarget, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("写出归档文件 %q 失败: %w", entry.Name, err)
	}
	n, copyErr := io.Copy(out, io.LimitReader(rc, maxExtractedFileSize+1))
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("解压归档文件 %q 失败: %w", entry.Name, copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if n > maxExtractedFileSize {
		return fmt.Errorf("归档单文件 %q 超过安全体积上限", entry.Name)
	}
	return nil
}
