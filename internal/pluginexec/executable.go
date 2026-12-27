package pluginexec

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"eucli-search/internal/protocol"
)

const (
	maxWireLineBytes     = 8 * 1024 * 1024
	defaultStopTimeoutMs = 2000
)

var requestCounter atomic.Uint64

// Executable runs a native executable provider plugin via stdio NDJSON protocol v1.
type Executable struct {
	manifest    protocol.Manifest
	pluginDir   string
	dataDir     string
	hostVersion string
	ExtraArgs   []string
	ExtraEnv    []string
}

// NewExecutable constructs an executable plugin runner for an installed plugin directory.
func NewExecutable(manifest protocol.Manifest, pluginDir, dataDir, hostVersion string) *Executable {
	return &Executable{
		manifest:    manifest,
		pluginDir:   pluginDir,
		dataDir:     dataDir,
		hostVersion: hostVersion,
	}
}

// Manifest returns the plugin's authoritative manifest.
func (e *Executable) Manifest() protocol.Manifest { return e.manifest }

// Probe starts the executable plugin in isolation and verifies hello -> ready -> stop handshake.
func (e *Executable) Probe(ctx context.Context, timeout time.Duration) error {
	if err := e.manifest.Validate(); err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sess, err := e.startSession(probeCtx)
	if err != nil {
		return err
	}
	return sess.closeGracefully()
}

// Execute runs a single search, extract, or health request over a fresh isolated stdio session.
func (e *Executable) Execute(ctx context.Context, req protocol.ExecuteRequest) (protocol.ExecuteResult, error) {
	reqCtx, cancel := resolveBudget(ctx, req.TimeoutMs)
	defer cancel()

	sess, err := e.startSession(reqCtx)
	if err != nil {
		return protocol.ExecuteResult{}, err
	}
	defer func() { _ = sess.closeGracefully() }()

	opType := req.Operation
	if opType == "" {
		opType = protocol.CapSearch
	}
	reqID := fmt.Sprintf("req-%d", requestCounter.Add(1))
	payload := req
	if err := sess.send(protocol.WireMessage{
		ProtocolVersion: protocol.VersionV1,
		Type:            opType,
		RequestID:       reqID,
		PluginID:        e.manifest.ID,
		Payload:         &payload,
	}); err != nil {
		return protocol.ExecuteResult{}, &protocol.ProviderError{
			Category: protocol.ErrCatProtocol,
			Message:  fmt.Sprintf("向可执行插件 %q 发送请求失败: %v", e.manifest.ID, err),
		}
	}

	reply, err := sess.recvWithContext(reqCtx)
	if err != nil {
		_ = sess.send(protocol.WireMessage{
			ProtocolVersion: protocol.VersionV1,
			Type:            "cancel",
			RequestID:       reqID,
		})
		cat := protocol.ErrCatProtocol
		if reqCtx.Err() != nil {
			cat = protocol.ErrCatTimeout
		}
		return protocol.ExecuteResult{}, &protocol.ProviderError{
			Category: cat,
			Message:  fmt.Sprintf("读取可执行插件 %q 响应失败: %v", e.manifest.ID, err),
		}
	}
	return decodeWireResult(e.manifest.ID, reqID, reply)
}

func decodeWireResult(pluginID, reqID string, reply protocol.WireMessage) (protocol.ExecuteResult, error) {
	if reply.ProtocolVersion != protocol.VersionV1 || reply.Type != "result" || reply.RequestID != reqID {
		return protocol.ExecuteResult{}, &protocol.ProviderError{
			Category: protocol.ErrCatProtocol,
			Message:  fmt.Sprintf("可执行插件 %q 返回非法协议信封（type=%q, protocolVersion=%d, requestId=%q）", pluginID, reply.Type, reply.ProtocolVersion, reply.RequestID),
		}
	}
	if reply.OK == nil || !*reply.OK {
		if reply.Error != nil {
			return protocol.ExecuteResult{}, reply.Error
		}
		return protocol.ExecuteResult{}, &protocol.ProviderError{
			Category: protocol.ErrCatUpstream,
			Message:  fmt.Sprintf("可执行插件 %q 返回失败但缺少错误详情", pluginID),
		}
	}
	if reply.Result == nil {
		return protocol.ExecuteResult{}, nil
	}
	return *reply.Result, nil
}

type execSession struct {
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      *bufio.Reader
	stderr      *bytes.Buffer
	stopTimeout time.Duration
	closed      bool
}

func (e *Executable) startSession(ctx context.Context) (*execSession, error) {
	binTarget, ok := e.manifest.BinaryForCurrentPlatform()
	if !ok {
		return nil, &protocol.ProviderError{
			Category: protocol.ErrCatInvalid,
			Code:     "PLATFORM_UNSUPPORTED",
			Message:  fmt.Sprintf("可执行插件 %q 未提供当前平台二进制", e.manifest.ID),
		}
	}
	if err := protocol.ValidateSafeRelativePath(binTarget.Path); err != nil {
		return nil, &protocol.ProviderError{Category: protocol.ErrCatProtocol, Message: err.Error()}
	}
	binPath := filepath.Join(e.pluginDir, filepath.FromSlash(binTarget.Path))
	if _, err := os.Stat(binPath); err != nil {
		return nil, &protocol.ProviderError{
			Category: protocol.ErrCatInvalid,
			Message:  fmt.Sprintf("可执行插件 %q 二进制文件不存在: %s", e.manifest.ID, binPath),
		}
	}
	if err := os.MkdirAll(e.dataDir, 0o755); err != nil {
		return nil, &protocol.ProviderError{
			Category: protocol.ErrCatInvalid,
			Message:  fmt.Sprintf("无法创建插件数据目录: %v", err),
		}
	}

	cmd := exec.Command(binPath, e.ExtraArgs...)
	cmd.Dir = e.pluginDir
	cmd.Env = append(os.Environ(), e.ExtraEnv...)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, &protocol.ProviderError{Category: protocol.ErrCatProtocol, Message: fmt.Sprintf("创建插件 stdin 失败: %v", err)}
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, &protocol.ProviderError{Category: protocol.ErrCatProtocol, Message: fmt.Sprintf("创建插件 stdout 失败: %v", err)}
	}
	if err := cmd.Start(); err != nil {
		return nil, &protocol.ProviderError{Category: protocol.ErrCatProtocol, Message: fmt.Sprintf("启动可执行插件 %q 失败: %v", e.manifest.ID, err)}
	}

	stopMs := e.manifest.StopTimeoutMs
	if stopMs <= 0 {
		stopMs = defaultStopTimeoutMs
	}
	sess := &execSession{
		cmd:         cmd,
		stdin:       stdin,
		stdout:      bufio.NewReaderSize(stdoutPipe, maxWireLineBytes),
		stderr:      &stderrBuf,
		stopTimeout: time.Duration(stopMs) * time.Millisecond,
	}

	if err := sess.handshake(ctx, e.manifest.ID, e.hostVersion, e.dataDir); err != nil {
		sess.forceKill()
		return nil, err
	}
	return sess, nil
}

func (s *execSession) handshake(ctx context.Context, pluginID, hostVersion, dataDir string) error {
	if err := s.send(protocol.WireMessage{
		ProtocolVersion: protocol.VersionV1,
		Type:            "hello",
		PluginID:        pluginID,
		HostVersion:     hostVersion,
		DataDir:         dataDir,
	}); err != nil {
		return &protocol.ProviderError{Category: protocol.ErrCatProtocol, Message: fmt.Sprintf("发送 hello 握手失败: %v", err)}
	}
	ready, err := s.recvWithContext(ctx)
	if err != nil {
		stderrMsg := strings.TrimSpace(s.stderr.String())
		return &protocol.ProviderError{
			Category: protocol.ErrCatProtocol,
			Message:  fmt.Sprintf("插件 %q 握手失败: %v (stderr=%q)", pluginID, err, stderrMsg),
		}
	}
	if ready.ProtocolVersion != protocol.VersionV1 || ready.Type != "ready" || ready.PluginID != pluginID {
		return &protocol.ProviderError{
			Category: protocol.ErrCatProtocol,
			Message:  fmt.Sprintf("插件 %q 握手应答非法（type=%q, protocolVersion=%d, pluginId=%q）", pluginID, ready.Type, ready.ProtocolVersion, ready.PluginID),
		}
	}
	return nil
}

func (s *execSession) send(msg protocol.WireMessage) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = s.stdin.Write(raw)
	return err
}

func (s *execSession) recvWithContext(ctx context.Context) (protocol.WireMessage, error) {
	type readRes struct {
		line []byte
		err  error
	}
	ch := make(chan readRes, 1)
	go func() {
		line, err := s.stdout.ReadBytes('\n')
		ch <- readRes{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return protocol.WireMessage{}, ctx.Err()
	case r := <-ch:
		if r.err != nil && len(bytes.TrimSpace(r.line)) == 0 {
			return protocol.WireMessage{}, r.err
		}
		var msg protocol.WireMessage
		if err := json.Unmarshal(bytes.TrimSpace(r.line), &msg); err != nil {
			return protocol.WireMessage{}, fmt.Errorf("解析插件 JSON 行失败: %w", err)
		}
		return msg, nil
	}
}

func (s *execSession) closeGracefully() error {
	if s.closed {
		return nil
	}
	s.closed = true
	_ = s.send(protocol.WireMessage{ProtocolVersion: protocol.VersionV1, Type: "stop"})
	_ = s.stdin.Close()

	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()

	timer := time.NewTimer(s.stopTimeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		s.forceKill()
		waitErr := <-done
		_ = waitErr
		return nil
	}
}

func (s *execSession) forceKill() {
	s.closed = true
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}
