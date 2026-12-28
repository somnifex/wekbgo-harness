package parser

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/types"
)

var minerVersion = regexp.MustCompile(`(?im)^(?:mineru(?:,? version)?[ :]+|version[ :]+)?v?([0-9]+\.[0-9]+\.[0-9]+[a-z0-9.+-]*)\s*$`)

// 长文档的进度日志可能超过内存预算。只保留末尾诊断，不中断转换器。
type minerLog struct{ buf *bytes.Buffer }

func (log *minerLog) Write(data []byte) (int, error) {
	const limit = 64 << 10
	n := len(data)
	if n > limit {
		data = data[n-limit:]
	}
	if excess := log.buf.Len() + len(data) - limit; excess > 0 {
		log.buf.Next(excess)
	}
	log.buf.Write(data)
	return n, nil
}

// MinerUError 只包含预先定义的操作提示，不包含命令输出、路径或原文。
type MinerUError string

func (e MinerUError) Error() string { return string(e) }

func localFailure(output []byte) error {
	s := strings.ToLower(string(output))
	switch {
	case strings.Contains(s, "out of memory"):
		return MinerUError("本地 MinerU 内存或显存不足")
	case strings.Contains(s, "cuda") || strings.Contains(s, "device not available") || strings.Contains(s, "device not supported"):
		return MinerUError("本地 MinerU 计算设备不可用，请检查设备与驱动")
	case strings.Contains(s, "model") || strings.Contains(s, "filenotfounderror"):
		return MinerUError("本地 MinerU 离线模型不可用，请检查模型目录和配置")
	default:
		return MinerUError("本地 MinerU 解析失败，请检查程序和离线模型")
	}
}

func basicDevice(data []byte) bool {
	var v struct {
		Backend string `json:"small_backend"`
		Device  string
		Tiers   []string `json:"pdf_image_tiers"`
	}
	return json.Unmarshal(data, &v) == nil && v.Backend == "onnx" && v.Device == "cpu" && slices.Contains(v.Tiers, "basic")
}

func localMiner(ctx context.Context, format string, data []byte, artifact *Artifact) (failure error) {
	defer func() {
		if failure == context.DeadlineExceeded {
			failure = MinerUError("本地 MinerU 解析超时")
		}
	}()
	exe, err := exec.LookPath("mineru-kit")
	kit := err == nil
	if !kit {
		exe, err = exec.LookPath("mineru")
		if err != nil {
			return MinerUError("本地 MinerU 程序未安装")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "wekbgo-harness-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	env := append(localEnv(), "MINERU_MODEL_SOURCE=local", "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1", "MINERU_LANG=en", "PYTHONDONTWRITEBYTECODE=1")
	if kit {
		// 使用独立配置，避免继承用户在 MinerU 中选择的远程引擎和自动更新。
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		models := filepath.Join(home, ".mineru", "models")
		if custom := os.Getenv("MINERU_MODEL_BASE_DIR"); filepath.IsAbs(custom) {
			models = custom
		}
		env = append(env, "MINERU_HOME="+dir, "MINERU_MODEL_BASE_DIR="+models, "MINERU_MODEL_SMALL_BACKEND=onnx", "MINERU_MODEL_ONNX_DEVICE=cpu", "MINERU_UPDATE_CHECK_ENABLED=false")
	}
	run := func(limit time.Duration, args ...string) ([]byte, error) {
		child, stop := context.WithTimeout(ctx, limit)
		defer stop()
		cmd := exec.CommandContext(child, exe, args...)
		cmd.Dir, cmd.Env, cmd.WaitDelay = dir, env, 3*time.Second
		out, diagnostics := new(bytes.Buffer), new(bytes.Buffer)
		cmd.Stdout, cmd.Stderr = &minerLog{out}, &minerLog{diagnostics}
		closeJob, e := startProcess(cmd)
		if e != nil {
			return nil, e
		}
		defer closeJob()
		e = cmd.Wait()
		if child.Err() != nil {
			return nil, child.Err()
		}
		if e != nil {
			return append(out.Bytes(), diagnostics.Bytes()...), e
		}
		return out.Bytes(), nil
	}
	output, err := run(45*time.Second, "--version")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	version := minerVersion.FindSubmatch(output)
	if err != nil || version == nil {
		return MinerUError("本地 MinerU 版本检测失败，请检查安装")
	}
	v := string(version[1])
	file := filepath.Join(dir, "document."+format)
	archive := filepath.Join(dir, "result.zip")
	args := []string{"-p", file, "-o", dir, "-b", "pipeline"}
	if kit {
		if !strings.HasPrefix(v, "4.") {
			return MinerUError("本地 MinerU 需要 Kit 4.x")
		}
		if _, err = run(90*time.Second, "models", "verify", "--tier", "basic"); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return MinerUError("本地 MinerU 离线模型未通过校验，请检查 Basic 模型")
		}
		output, err = run(90*time.Second, "hardware", "detect", "--json")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || !basicDevice(output) {
			return MinerUError("本地 MinerU 设备检测未通过，请检查 CPU 和 ONNX Runtime")
		}
		args = []string{"parse", file, "-o", archive, "--tier", "basic", "--format", "zip", "--disable-image-analysis"}
		artifact.Engine = "mineru/local/basic/onnx/cpu/" + v
	} else {
		if !strings.HasPrefix(v, "2.") && !strings.HasPrefix(v, "3.") {
			return MinerUError("本地 MinerU 缺少对应版本的 mineru-kit")
		}
		artifact.Engine = "mineru/local/pipeline/" + v
	}
	if err = os.WriteFile(file, data, 0600); err != nil {
		return err
	}
	output, err = run(15*time.Minute, args...)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return localFailure(output)
	}
	if kit {
		info, e := os.Lstat(archive)
		if e != nil || !info.Mode().IsRegular() {
			return ErrFormat
		}
		if info.Size() > MaxFileSize {
			return ErrLimit
		}
		raw, e := os.ReadFile(archive)
		if e != nil {
			return e
		}
		result, e := docparser.ReadMinerUArchive(raw, format)
		if e != nil {
			return e
		}
		if format == "pdf" && len(result.SourceBlocks) == 0 {
			return MinerUError("本地 MinerU 无法定位原页，请检查解析结果")
		}
		artifact.Pages, err = minerPages(result, data)
		return err
	}
	results, err := filepath.Glob(filepath.Join(dir, "document", "*", "document.md"))
	if err != nil || len(results) != 1 {
		return ErrFormat
	}
	req := &types.ReadRequest{FileContent: data, FileName: filepath.Base(file), FileType: format}
	artifact.Pages, err = localResult(ctx, filepath.Dir(results[0]), req)
	return err
}

func localResult(ctx context.Context, dir string, req *types.ReadRequest) ([]Page, error) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	var total int64
	count := 0
	err := filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return ErrFormat
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel != "document.md" && rel != "document_content_list.json" && rel != "document_middle_json.json" && !strings.HasPrefix(rel, "images/") {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		count++
		if count > 10000 || total > MaxFileSize || info.Size() > maxResult {
			return ErrLimit
		}
		src, err := os.Open(file)
		if err != nil {
			return err
		}
		defer src.Close()
		dst, err := z.CreateHeader(&zip.FileHeader{Name: rel, Method: zip.Store})
		if err != nil {
			return err
		}
		_, err = io.CopyN(dst, src, info.Size())
		return err
	})
	if err != nil {
		return nil, err
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	result, err := docparser.ReadMinerUArchive(buf.Bytes(), req.FileType)
	if err != nil {
		return nil, err
	}
	return minerPages(result, req.FileContent)
}
