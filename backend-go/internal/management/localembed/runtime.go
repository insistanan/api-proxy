package localembed

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

//go:embed worker.py
var script string

type Manager struct {
	root   string
	mu     sync.Mutex
	cmd    *exec.Cmd
	model  string
	idle   *time.Timer
	input  io.WriteCloser
	output *json.Decoder
	stderr bytes.Buffer
	closed bool
}

func New(root string) *Manager { return &Manager{root: root} }
func (m *Manager) python() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(m.root, "env", "Scripts", "python.exe")
	}
	return filepath.Join(m.root, "env", "bin", "python")
}
func (m *Manager) prepare(ctx context.Context, progress Progress) error {
	uv, err := m.bootstrap(ctx, progress)
	if err != nil {
		return err
	}
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, uv, args...)
		hideWindow(cmd)
		cmd.Env = append(os.Environ(), "UV_NO_CONFIG=1", "UV_PYTHON_INSTALL_DIR="+filepath.Join(m.root, "python"), "UV_CACHE_DIR="+filepath.Join(m.root, "cache"))
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("推理环境安装失败：%w，%s", err, tail(out))
		}
		return nil
	}
	progress("安装共享 Python 环境", 0, 0)
	if _, err := os.Stat(m.python()); os.IsNotExist(err) {
		if err = run("venv", "--managed-python", "--python", "3.12", filepath.Join(m.root, "env")); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	progress("安装 ONNX Runtime 和分词器", 0, 0)
	return run("pip", "install", "--python", m.python(), "--only-binary", ":all:", "--default-index", "https://pypi.org/simple", "numpy==2.2.6", "tokenizers==0.21.4", "onnxruntime==1.22.1")
}
func tail(b []byte) string { return string(b[max(len(b)-1200, 0):]) }
func (m *Manager) stop() error {
	if m.cmd == nil {
		return nil
	}
	if m.idle != nil {
		m.idle.Stop()
	}
	err := m.input.Close()
	wait := m.cmd.Wait()
	m.cmd = nil
	return errors.Join(err, wait)
}
func (m *Manager) Close() error { m.mu.Lock(); defer m.mu.Unlock(); m.closed = true; return m.stop() }
func (m *Manager) Remove(id string) error {
	if _, err := lookup(id); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.model == id {
		if err := m.stop(); err != nil {
			return err
		}
	}
	dir := filepath.Join(m.root, id)
	for _, name := range []string{"ready", "tokenizer.json", "model_quantized.onnx", "tokenizer.json.part", "model_quantized.onnx.part"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Remove(dir)
}
func (m *Manager) Embed(ctx context.Context, id string, texts []string, query bool) ([][]float32, int, error) {
	v, err := lookup(id)
	if err != nil {
		return nil, 0, err
	}
	ready, err := os.ReadFile(filepath.Join(m.root, id, "ready"))
	if err != nil || string(ready) != v.Revision {
		return nil, 0, fmt.Errorf("请先安装本地模型 %s", id)
	}
	return m.run(ctx, v, texts, query)
}

func (m *Manager) run(ctx context.Context, v Model, texts []string, query bool) ([][]float32, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, 0, fmt.Errorf("本地推理服务已关闭")
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if m.cmd != nil && m.model != v.ID {
		if err := m.stop(); err != nil {
			return nil, 0, err
		}
	}
	if m.cmd == nil {
		cmd := exec.Command(m.python(), "-I", "-X", "utf8", "-u", "-c", script, filepath.Join(m.root, v.ID))
		hideWindow(cmd)
		m.stderr.Reset()
		cmd.Stderr = &m.stderr
		in, err := cmd.StdinPipe()
		if err != nil {
			return nil, 0, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, 0, err
		}
		if err = cmd.Start(); err != nil {
			return nil, 0, err
		}
		m.cmd, m.input, m.output, m.model = cmd, in, json.NewDecoder(out), v.ID
	}
	if m.idle != nil {
		m.idle.Stop()
	}
	proc := m.cmd.Process
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			log.Printf("取消本地推理失败: %v", err)
		}
	})
	var result struct {
		Vectors [][]float32
		Tokens  int
	}
	err := json.NewEncoder(m.input).Encode(map[string]any{"texts": texts, "query": query})
	if err == nil {
		err = m.output.Decode(&result)
	}
	if !stop() {
		<-done
		err = ctx.Err()
	}
	if err != nil {
		err = errors.Join(err, m.stop())
		return nil, 0, fmt.Errorf("本地推理失败: %w %s", err, tail(m.stderr.Bytes()))
	}
	var idle *time.Timer
	idle = time.AfterFunc(5*time.Minute, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.idle == idle {
			if err := m.stop(); err != nil {
				log.Printf("释放本地模型失败: %v", err)
			}
		}
	})
	m.idle = idle
	if len(result.Vectors) != len(texts) {
		return nil, 0, fmt.Errorf("返回向量数不正确")
	}
	for _, vec := range result.Vectors {
		if len(vec) != v.Dimensions {
			return nil, 0, fmt.Errorf("模型输出维度与目录不符")
		}
	}
	return result.Vectors, result.Tokens, nil
}
