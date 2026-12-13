package localembed

import (
	"archive/zip"
	"context"
	"crypto/sha256"

	"errors"
	"fmt"
	"insistanan/api-proxy/internal/storage/atomicfile"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Model struct {
	ID                 string `json:"id"`
	Language           string `json:"language"`
	Description        string `json:"description"`
	Dimensions         int    `json:"dimensions"`
	Revision           string `json:"revision"`
	Size               int64  `json:"size"`
	Installed          bool   `json:"installed"`
	Partial            bool   `json:"partial"`
	weights, tokenizer file
}
type file struct {
	size int64
	sum  string
}

var catalog = []Model{
	{ID: "multilingual-e5-small", Language: "多语言", Description: "中英混合资料与跨语言检索", Dimensions: 384, Revision: "761b726dd34fb83930e26aab4e9ac3899aa1fa78", weights: file{118308185, "f80102d3f2a1229f387d3c81909990d8945513e347b0eab049f7de3c6f98c193"}, tokenizer: file{17082730, "0b44a9d7b51c3c62626640cda0e2c2f70fdacdc25bbbd68038369d14ebdf4c39"}},
	{ID: "bge-small-zh-v1.5", Language: "中文", Description: "中文提示词、短句和文档", Dimensions: 512, Revision: "75c43b069aac4d136ba6bc1122f995fedcfd2781", weights: file{24010842, "15b717c382bcb518ba457b93ea6850ede7f4f1cd8937454aa06972366cd19bcc"}, tokenizer: file{439125, "48cea5d44424912a6fd1ea647bf4fe50b55ab8b1e5879c3275f80e339e8fae26"}},
	{ID: "bge-small-en-v1.5", Language: "英文", Description: "英文技能与技术文档", Dimensions: 384, Revision: "ea104dacec62c0de699686887e3f920caeb4f3e3", weights: file{34014426, "6c9c6101a956d62dfb5e7190c538226c0c5bb9cb27b651234b6df063ee7dbfe4"}, tokenizer: file{711396, "d241a60d5e8f04cc1b2b3e9ef7a4921b27bf526d9f6050ab90f9267a1f9e5c66"}},
	{ID: "all-MiniLM-L6-v2", Language: "英文", Description: "轻量英文短句匹配", Dimensions: 384, Revision: "751bff37182d3f1213fa05d7196b954e230abad9", weights: file{22972370, "afdb6f1a0e45b715d0bb9b11772f032c399babd23bfc31fed1c170afc848bdb1"}, tokenizer: file{711661, "da0e79933b9ed51798a3ae27893d3c5fa4a201126cef75586296df9b4d2c62a0"}},
}

var modelFiles = []string{"ready", "tokenizer.json", "model_quantized.onnx", "tokenizer.json.part", "model_quantized.onnx.part"}

func (m *Manager) Models() ([]Model, error) {
	out := append([]Model(nil), catalog...)
	for i, v := range out {
		out[i].Size = v.tokenizer.size + v.weights.size
		b, err := os.ReadFile(filepath.Join(m.root, v.ID, "ready"))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		out[i].Installed = string(b) == v.Revision
		if !out[i].Installed {
			for _, name := range modelFiles {
				if _, err := os.Stat(filepath.Join(m.root, v.ID, name)); err == nil {
					out[i].Partial = true
					break
				} else if !os.IsNotExist(err) {
					return nil, err
				}
			}
		}
	}
	return out, nil
}
func lookup(id string) (Model, error) {
	for _, v := range catalog {
		if v.ID == id {
			return v, nil
		}
	}
	return Model{}, fmt.Errorf("未知本地模型 %q", id)
}

type Progress func(string, int64, int64)

func (m *Manager) Install(ctx context.Context, id string, mirror bool, report Progress) error {
	v, err := lookup(id)
	if err != nil {
		return err
	}
	host := "https://huggingface.co"
	if mirror {
		host = "https://hf-mirror.com"
	}
	base := host + "/Xenova/" + id + "/resolve/" + v.Revision + "/"
	dir := filepath.Join(m.root, id)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var done int64
	report("下载 "+id, 0, v.weights.size+v.tokenizer.size)
	for _, asset := range []struct {
		path string
		file
	}{{"tokenizer.json", v.tokenizer}, {"onnx/model_quantized.onnx", v.weights}} {
		err = fetch(ctx, base+asset.path, filepath.Join(dir, filepath.Base(asset.path)), asset.file, func(n int64) { report("下载 "+id, done+n, v.weights.size+v.tokenizer.size) })
		if err != nil {
			return err
		}
		done += asset.size
	}
	report("准备共享推理环境", 0, 0)
	if err = m.prepare(ctx, report); err != nil {
		return err
	}
	report("加载本地模型", 0, 0)
	if _, _, err = m.run(ctx, v, []string{"ready"}, false); err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(dir, "ready"), []byte(v.Revision), atomicfile.Options{})
}
func fetch(ctx context.Context, url, path string, want file, report func(int64)) error {
	if _, err := os.Stat(path); err == nil {
		if err = verify(path, want); err == nil {
			report(want.size)
			return nil
		}
		if err = os.Remove(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	part := path + ".part"
	var pos int64
	if info, err := os.Stat(part); err == nil {
		pos = info.Size()
	} else if !os.IsNotExist(err) {
		return err
	}
	if pos < want.size {
		report(pos)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		if pos > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", pos))
		}
		client := http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if r.URL.Scheme != "https" || len(via) > 8 {
				return fmt.Errorf("下载重定向无效")
			}
			return nil
		}}
		res, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("无法连接下载源 %s: %w", req.URL.Host, err)
		}
		defer res.Body.Close()
		mode := os.O_CREATE | os.O_WRONLY
		switch res.StatusCode {
		case 200:
			pos = 0
			report(pos)
			mode |= os.O_TRUNC
		case 206:
			if !strings.HasPrefix(res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", pos)) {
				return fmt.Errorf("下载源返回的续传位置有误")
			}
			mode |= os.O_APPEND
		default:
			return fmt.Errorf("下载源 %s 返回 HTTP %d", req.URL.Host, res.StatusCode)
		}
		f, err := os.OpenFile(part, mode, 0600)
		if err != nil {
			return err
		}
		reader := io.LimitReader(res.Body, want.size-pos+1)
		buf := make([]byte, 128<<10)
		for {
			n, readErr := reader.Read(buf)
			if n > 0 {
				if _, err = f.Write(buf[:n]); err != nil {
					break
				}
				pos += int64(n)
				report(pos)
			}
			if readErr != nil {
				if readErr != io.EOF {
					err = readErr
				}
				break
			}
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		if pos < want.size {
			return fmt.Errorf("下载未完成，请继续下载")
		}
	}
	if err := verify(part, want); err != nil {
		return errors.Join(err, os.Remove(part))
	}
	return os.Rename(part, path)
}
func verify(path string, want file) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	if err != nil {
		return err
	}
	if n != want.size || fmt.Sprintf("%x", hash.Sum(nil)) != want.sum {
		return fmt.Errorf("%s 文件校验失败，请重新下载", filepath.Base(path))
	}
	return nil
}

func (m *Manager) bootstrap(ctx context.Context, report Progress) (string, error) {
	wheel, ok := wheels[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return "", fmt.Errorf("尚未提供该平台的本地推理环境")
	}
	name := "uv"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(m.root, name)
	if _, err := os.Stat(binary); err == nil {
		return binary, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	path := filepath.Join(m.root, "uv.whl")
	err := fetch(ctx, "https://files.pythonhosted.org/packages/"+wheel.path, path, wheel.file, func(n int64) { report("下载共享运行时管理器", n, wheel.size) })
	if err != nil {
		return "", err
	}
	bundle, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer bundle.Close()
	for _, f := range bundle.File {
		if filepath.Base(f.Name) != name {
			continue
		}
		src, err := f.Open()
		if err != nil {
			return "", err
		}
		defer src.Close()
		err = atomicfile.WriteFunc(binary, func(w io.Writer) error { _, err := io.Copy(w, src); return err }, atomicfile.Options{Mode: 0700})
		if err != nil {
			return "", err
		}
		return binary, nil
	}
	return "", fmt.Errorf("运行时安装包缺少 %s", name)
}

var wheels = map[string]struct {
	file
	path string
}{
	"windows/amd64": {file{24176234, "3da90c197e8e9f5d49862556fa9f4a9dd5b8617c0bbcc88585664e777209a315"}, "89/c8/d314c4aab369aa105959a6b266e3e082a1252b8517564ea7a28b439726a2/uv-0.10.10-py3-none-win_amd64.whl"},
	"linux/amd64":   {file{23667652, "4f9fd7f62df91c2d91c02e2039d4c5bad825077d04ebd27af8ea35a8cc736daf"}, "85/71/6fb74f35ef3afdb6b3f77e35a29a571a5c789e89d97ec5cb7fd1285eb48e/uv-0.10.10-py3-none-musllinux_1_1_x86_64.whl"},
	"linux/arm64":   {file{22334006, "5dd85cc8ff9fa967c02c3edbf2b77d54b56bedcb56b323edec0df101f37f26e2"}, "93/c4/f3f832e4871b2bb86423c4cdbbd40b10c835a426449e86951f992d63120a/uv-0.10.10-py3-none-manylinux_2_17_aarch64.manylinux2014_aarch64.musllinux_1_1_aarch64.whl"},
	"darwin/amd64":  {file{21857826, "ee47b5bc1b8ccd246a3801611b2b71c8107db3a2b528e64463d737fd8e4f2798"}, "14/44/4e8db982a986a08808cc5236e73c12bd6619823b3be41c9d6322d4746ebd/uv-0.10.10-py3-none-macosx_10_12_x86_64.whl"},
	"darwin/arm64":  {file{20381437, "009a4c534e83bada52c8e2cccea6250e3486d01d609e4eb874cd302e2e534269"}, "6f/98/aca12549cafc4c0346b04f8fed7f7ee3bfc2231b45b7e59d062d5b519746/uv-0.10.10-py3-none-macosx_11_0_arm64.whl"},
	"windows/arm64": {file{22561685, "3873b965d62b282ab51e328f4b15a760b32b11a7231dc3fe658fa11d98f20136"}, "e8/89/ea5852f4dadf01d6490131e5be88b2e12ea85b9cd5ffdc2efc933a3b6892/uv-0.10.10-py3-none-win_arm64.whl"},
}
