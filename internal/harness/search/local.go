package search

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// The selected offline bundle contains model.onnx, tokenizer.json, LICENSE and
// a manifest mapping those names to SHA-256. Pin the manifest itself separately.
func verifyPackage(dir, pin string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("本地嵌入包需要绝对路径")
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return "", errors.New("本地嵌入包不可用")
	}
	defer r.Close()
	raw, err := r.ReadFile("manifest.json")
	id := fmt.Sprintf("%x", sha256.Sum256(raw))
	var files map[string]string
	if err != nil || pin != id || json.Unmarshal(raw, &files) != nil {
		return "", errors.New("本地嵌入包清单校验失败")
	}
	for _, name := range []string{"model.onnx", "tokenizer.json", "LICENSE"} {
		f, e := r.Open(name)
		if e != nil {
			return "", errors.New("本地嵌入包缺少文件")
		}
		h := sha256.New()
		n, e := io.Copy(h, f)
		f.Close()
		if n == 0 || e != nil || files[name] != fmt.Sprintf("%x", h.Sum(nil)) {
			return "", errors.New("本地嵌入包文件校验失败")
		}
	}
	return id, nil
}

const worker = `import sys,json,os,numpy as np,onnxruntime as ort
from tokenizers import Tokenizer
root=sys.argv[1]
tok=Tokenizer.from_file(os.path.join(root,'tokenizer.json'))
with open(os.path.join(root,'manifest.json'),encoding='utf8') as manifest:
    cls=json.load(manifest).get('pooling')=='cls'
if hasattr(tok,'compile'):
    tok.truncation=None
    tok.padding=None
    tok=tok.compile()
else:
    tok.no_truncation()
    tok.no_padding()

def segments(text):
    enc=tok.encode(text)
    ids=enc.ids
    if not cls or len(ids)<=512:
        yield ids,enc.attention_mask,enc.type_ids
        return
    # The bundled Chinese BGE tokenizer wraps a single sequence in CLS and SEP.
    if tok.encode('').ids!=[ids[0],ids[-1]]:
        raise ValueError('Unexpected special tokens')
    for i in range(1,len(ids)-1,510):
        window=ids[:1]+ids[i:min(i+510,len(ids)-1)]+ids[-1:]
        yield window,[1]*len(window),[0]*len(window)

s=ort.InferenceSession(os.path.join(root,'model.onnx'),providers=['CPUExecutionProvider'])
keys={i.name for i in s.get_inputs()}
results=[]
for text in json.loads(sys.stdin.buffer.read()):
    windows=[]
    for ids,attention,types in segments(text):
        vals={'input_ids':ids,'attention_mask':attention,'token_type_ids':types}
        feed={k:np.array([vals[k]],dtype=np.int64) for k in keys}
        x=s.run(None,feed)[0]
        if x.ndim==3:
            mask=np.array(attention,dtype=np.float32)[:,None]
            x=x[:,0] if cls else np.sum(x[0]*mask,axis=0,keepdims=True)/max(1,mask.sum())
        windows.append(x[0])
    results.append(np.mean(windows,axis=0).tolist())
print(json.dumps(results,allow_nan=False))`

func pythonCommand(ctx context.Context, program string, args ...string) *exec.Cmd {
	python := os.Getenv("WEKBGO_EMBEDDING_PYTHON")
	if python == "" {
		python = os.Getenv("WEKBGO_PYTHON")
	}
	if python == "" {
		python = "python"
	}
	cmd := exec.CommandContext(ctx, python, append([]string{"-I", "-B", "-c", program}, args...)...)
	for _, key := range []string{"PATH", "SYSTEMROOT", "WINDIR", "USERPROFILE", "TEMP", "TMP", "HOME", "LANG", "LOCALAPPDATA", "APPDATA"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	return cmd
}

func onnx(ctx context.Context, dir string, inputs []string) ([][]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := pythonCommand(ctx, worker, dir)
	data, _ := json.Marshal(inputs)
	cmd.Stdin = bytes.NewReader(data)
	raw, e := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var output [][]float32
	if e != nil || json.Unmarshal(raw, &output) != nil || len(output) != len(inputs) {
		return nil, errors.New("本地 ONNX 嵌入失败，请检查 Python 依赖、模型格式和上下文长度")
	}
	return output, nil
}
