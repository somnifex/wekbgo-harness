"""Run a local DocLayNet detector with decoded XYXY, score, class output."""
import io
import json
import sys

import numpy as np
import onnxruntime as ort
from PIL import Image

classes = ['caption', 'footnote', 'equation', 'list_item', 'footnote', 'caption',
           'image', 'paragraph_title', 'table', 'text', 'title']
model = ort.InferenceSession(sys.argv[1], providers=['CPUExecutionProvider'])
source = model.get_inputs()[0]
_, channels, h, w = source.shape
if channels != 3 or not (0 < h <= 2048 and 0 < w <= 2048):
    raise ValueError('invalid layout input')
im = Image.new('RGB', (w, h), 'white') if sys.argv[2] == '0' else Image.open(io.BytesIO(sys.stdin.buffer.read())).convert('RGB')
# Preserve aspect ratio and map detections back through the actual pixel padding.
scale = min(w / im.width, h / im.height)
rw, rh = max(1, round(im.width * scale)), max(1, round(im.height * scale))
left, top = (w - rw) // 2, (h - rh) // 2
canvas = Image.new('RGB', (w, h), (114, 114, 114))
canvas.paste(im.resize((rw, rh), Image.Resampling.BILINEAR), (left, top))
pixels = np.asarray(canvas, dtype=np.float32).transpose(2, 0, 1)[None] / 255
rows = model.run(None, {source.name: pixels})[0]
if rows.ndim == 3 and rows.shape[0] == 1:
    rows = rows[0]
if rows.ndim != 2 or rows.shape[1] != 6:
    raise ValueError('expected Nx6 layout output')
if len(rows) > 100000:
    raise ValueError('too many detections')
if sys.argv[2] == '0':
    sys.exit(0)
blocks = []
for x1, y1, x2, y2, score, label in rows.tolist():
    if score < 0.5:
        continue
    if not 0 <= label < len(classes) or int(label) != label:
        raise ValueError('invalid layout label')
    x1, x2 = max(0, x1 - left), min(rw, x2 - left)
    y1, y2 = max(0, y1 - top), min(rh, y2 - top)
    if x1 >= x2 or y1 >= y2:
        continue
    if len(blocks) >= 256:
        raise ValueError('too many regions')
    blocks.append(dict(kind=classes[int(label)], confidence=score,
                       box=[x1/rw, y1/rh, x2/rw, y2/rh]))
blocks.sort(key=lambda block: (block['box'][1], block['box'][0]))
print(json.dumps(dict(page=int(sys.argv[2]), width=im.width, height=im.height,
                      unit='normalized', blocks=blocks), allow_nan=False))
