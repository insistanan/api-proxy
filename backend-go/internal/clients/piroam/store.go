package piroam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"insistanan/api-proxy/internal/clients/filetxn"
	"insistanan/api-proxy/internal/protocol/codec"
)

// ErrLocked 表示另一个管理操作正持有实例配置锁。
var ErrLocked = errors.New("Pi Roam 实例配置正被其他管理操作占用")

const managerLockName = ".pi-roam-manager.lock"

// Store 封装 Pi Roam 实例 models.json 的读取与安全写入。
type Store struct {
	// BackupDir 为写前备份根目录；为空时不创建备份。
	BackupDir string
}

// NewStore 创建 Store，备份目录默认放在 api-proxy 的 .config/backups/pi-roam。
func NewStore(backupDir string) *Store {
	return &Store{BackupDir: backupDir}
}

// DefaultBackupDir 返回默认备份目录。
func DefaultBackupDir() (string, error) {
	if _, err := ServerRoot(); err != nil {
		return "", err
	}
	workingDir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(workingDir, ".config", "backups", "pi-roam"), nil
}

// SHA256Hex 计算字节流的 SHA-256 十六进制摘要。
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// RevisionOfRaw 在文件缺失时返回空字符串。
func RevisionOfRaw(raw []byte) string {
	if raw == nil {
		return ""
	}
	return SHA256Hex(raw)
}

// InstanceStatus 描述单个实例目录及 models.json 状态。
type InstanceStatus struct {
	Name           string `json:"name"`
	ConfigDir      string `json:"configDir"`
	Exists         bool   `json:"exists"`
	Writable       bool   `json:"writable"`
	ModelsPath     string `json:"modelsPath"`
	ModelsExists   bool   `json:"modelsExists"`
	ModelsRevision string `json:"modelsRevision"`
}

// Status 描述共享配置目录与实例列表。
type Status struct {
	SharedDir         string           `json:"sharedDir"`
	SharedAgentsPath  string           `json:"sharedAgentsPath"`
	SharedMCPPath     string           `json:"sharedMCPPath"`
	SharedSkillsDir   string           `json:"sharedSkillsDir"`
	SharedExists      bool             `json:"sharedExists"`
	SharedWritable    bool             `json:"sharedWritable"`
	Instances         []InstanceStatus `json:"instances"`
	DefaultInstance   string           `json:"defaultInstance"`
	InstanceNameRules string           `json:"instanceNameRules"`
}

// InspectStatus 探测共享目录与所有实例的读写状态。
func InspectStatus() (Status, error) {
	sharedDir, err := SharedConfigDir()
	if err != nil {
		return Status{}, err
	}
	status := Status{
		SharedDir:         sharedDir,
		SharedAgentsPath:  filepath.Join(sharedDir, "AGENTS.md"),
		SharedMCPPath:     filepath.Join(sharedDir, "mcp.json"),
		SharedSkillsDir:   filepath.Join(sharedDir, "skills"),
		DefaultInstance:   DefaultInstance,
		InstanceNameRules: "^[a-z0-9_-]+$",
	}
	sharedProbe, err := configProbeDir(sharedDir)
	if err != nil {
		return Status{}, fmt.Errorf("检查 Pi Roam 共享配置目录失败: %w", err)
	}
	status.SharedExists = sharedProbe == sharedDir
	createErr, cleanupErr := filetxn.ProbeDirWritable(sharedProbe, ".pi-roam-write-probe-*")
	if cleanupErr != nil {
		return Status{}, fmt.Errorf("清理 Pi Roam 写权限探针失败: %w", cleanupErr)
	}
	status.SharedWritable = createErr == nil

	instances, err := Instances()
	if err != nil {
		return Status{}, err
	}
	status.Instances = make([]InstanceStatus, 0, len(instances))
	for _, name := range instances {
		dir, err := InstanceDir(name)
		if err != nil {
			return Status{}, err
		}
		probeDir, err := configProbeDir(dir)
		if err != nil {
			return Status{}, fmt.Errorf("检查 Pi Roam 实例 %s 配置目录失败: %w", name, err)
		}
		probeErr, cleanupErr := filetxn.ProbeDirWritable(probeDir, ".pi-roam-write-probe-*")
		if cleanupErr != nil {
			return Status{}, fmt.Errorf("清理 Pi Roam 实例 %s 写权限探针失败: %w", name, cleanupErr)
		}
		item := InstanceStatus{
			Name:       name,
			ConfigDir:  dir,
			Exists:     probeDir == dir,
			Writable:   probeErr == nil,
			ModelsPath: filepath.Join(dir, "models.json"),
		}
		if item.Exists {
			raw, exists, err := ReadRaw(item.ModelsPath)
			if err != nil {
				return Status{}, fmt.Errorf("读取 Pi Roam 实例 %s models.json 失败: %w", name, err)
			}
			item.ModelsExists = exists
			item.ModelsRevision = RevisionOfRaw(raw)
		}
		status.Instances = append(status.Instances, item)
	}
	return status, nil
}

// ReadRaw 读取文件原始内容；不存在时返回 (nil, false, nil)。
func ReadRaw(path string) ([]byte, bool, error) {
	raw, err := filetxn.Read(path)
	if err != nil {
		return nil, true, err
	}
	return raw, raw != nil, nil
}

// configProbeDir 寻找最近存在的目录用于写权限探测。
func configProbeDir(dir string) (string, error) {
	for {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			parent := filepath.Dir(dir)
			if parent == dir {
				return "", err
			}
			dir = parent
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			info, err = os.Stat(dir)
			if err != nil {
				return "", err
			}
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%s 不是目录", dir)
		}
		return dir, nil
	}
}

func instanceModelsPath(name string) (string, error) {
	dir, err := InstanceDir(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "models.json"), nil
}

// ReadProviders 读取实例 models.json 中的 provider 映射，兼容 JSONC。
func (s *Store) ReadProviders(instance string) (map[string]ProviderConfig, map[string]json.RawMessage, []byte, bool, error) {
	path, err := instanceModelsPath(instance)
	if err != nil {
		return nil, nil, nil, false, err
	}
	raw, exists, err := ReadRaw(path)
	if err != nil {
		return nil, nil, raw, exists, err
	}
	if !exists {
		return make(map[string]ProviderConfig), make(map[string]json.RawMessage), nil, false, nil
	}
	root, err := decodeJSONC(raw)
	if err != nil {
		return nil, nil, raw, true, err
	}
	rawProviders, err := objectRawValue(root[KeyProvider])
	if err != nil {
		return nil, nil, raw, true, fmt.Errorf("providers 字段必须是 JSON 对象: %w", err)
	}
	providers := make(map[string]ProviderConfig, len(rawProviders))
	for id, rawProvider := range rawProviders {
		var provider ProviderConfig
		if err := json.Unmarshal(rawProvider, &provider); err != nil {
			return nil, nil, raw, true, fmt.Errorf("provider %s 解析失败: %w", id, err)
		}
		providers[id] = provider
	}
	return providers, root, raw, true, nil
}

// MutateProviders 在同一文件快照上修改 provider 映射，保留根级与 provider 未知字段。
func (s *Store) MutateProviders(instance, revision string, mutate func(map[string]ProviderConfig) error) (string, string, error) {
	path, err := instanceModelsPath(instance)
	if err != nil {
		return "", "", err
	}
	providers, root, raw, exists, err := s.ReadProviders(instance)
	if err != nil {
		return "", "", err
	}
	if exists && revision == "" {
		return "", "", filetxn.ErrRevisionRequired
	}
	// 文件缺失和存在但为空是两个版本，不能都按空字节串求摘要。
	if revision != RevisionOfRaw(raw) {
		return "", "", filetxn.ErrConflict
	}
	if err := mutate(providers); err != nil {
		return "", "", err
	}
	root[KeyProvider], err = json.Marshal(providers)
	if err != nil {
		return "", "", fmt.Errorf("序列化 Pi Roam 供应商失败: %w", err)
	}
	data, err := codec.MarshalJSONIndentNoEscape(root, "", "  ")
	if err != nil {
		return "", "", err
	}
	backupDir := ""
	if s.BackupDir != "" {
		backupDir = instanceBackupDir(s.BackupDir, instance)
	}
	result, err := writeFileAtomic(path, data, backupDir, raw)
	if err != nil {
		return "", "", err
	}
	return result.Path, result.Revision, nil
}

// LockAndCheck 获取实例管理锁；实例目录在首次写入时才创建。
func (s *Store) LockAndCheck(ctx context.Context, instance string) (func(), error) {
	dir, err := InstanceDir(instance)
	if err != nil {
		return nil, err
	}
	return acquireManagerLock(ctx, dir)
}

func acquireManagerLock(ctx context.Context, configDir string) (func(), error) {
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(configDir, managerLockName), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("打开管理锁失败: %w", err)
	}
	closeFile := func() {
		if err := file.Close(); err != nil {
			log.Printf("[PiRoam-Lock] 关闭管理锁失败: %v", err)
		}
	}
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := waitCtx.Err(); err != nil {
			closeFile()
			return nil, err
		}
		locked, err := tryManagerFileLock(file)
		if err != nil {
			closeFile()
			return nil, fmt.Errorf("获取管理锁失败: %w", err)
		}
		if locked {
			return closeFile, nil
		}
		select {
		case <-waitCtx.Done():
			closeFile()
			return nil, errors.Join(ErrLocked, waitCtx.Err())
		case <-tick.C:
		}
	}
}

// WriteResult 是一次安全写入的结果。
type WriteResult struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Backup   string `json:"backup"`
}

func writeFileAtomic(path string, data []byte, backupDir string, expected []byte) (WriteResult, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return WriteResult{}, fmt.Errorf("创建目录失败: %w", err)
	}
	previous, exists, err := ReadRaw(path)
	if err != nil {
		return WriteResult{}, fmt.Errorf("读取现有文件失败: %w", err)
	}
	if (previous == nil) != (expected == nil) || !bytes.Equal(previous, expected) {
		return WriteResult{}, filetxn.ErrConflict
	}
	var backupPath string
	if exists && len(previous) > 0 && backupDir != "" {
		backupPath, err = filetxn.Backup(backupDir, filepath.Base(path), previous)
		if err != nil {
			return WriteResult{}, err
		}
	}
	return WriteResult{
		Path:     path,
		Revision: SHA256Hex(data),
		Backup:   backupPath,
	}, filetxn.Replace(path, previous, data, "", 0600)
}

func objectRawValue(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		return make(map[string]json.RawMessage), nil
	}
	result := make(map[string]json.RawMessage)
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, fmt.Errorf("字段必须是 JSON 对象，不能是 null")
	}
	return result, nil
}
