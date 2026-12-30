"""One authorized document in stdin. Emit JSON or a single PNG on stdout."""
import contextlib
import io
import json
import re
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import zipfile
import os

# 只追加随当前插件构建的 CPython 依赖，尊重显式指定的解释器与已有包。
if sys.platform == 'win32' and sys.version_info[:2] == (3, 12) and os.environ.get('WEKBGO_READER_LIB'):
    sys.path.append(os.environ['WEKBGO_READER_LIB'])

collect_figures = os.getenv('WEKBGO_FIGURES') == 'true'
native_only = False
text_only = False


MAX_PIXELS = 40_000_000


def join_accounting_marks(rows, cells):
    # 部分财报用极窄的独立列对齐右括号。只修复同一行相邻的金额，保留原列数。
    for values, boxes in zip(rows, cells):
        for j in range(1, min(len(values), len(boxes))):
            if values[j].strip() != ')' or not re.fullmatch(r'\(\d+(?:,\d{3})*(?:\.\d+)?%?', values[j-1].strip()):
                continue
            left, right = boxes[j-1:j+1]
            if not left or not right or right[2]-right[0] > .015:
                continue
            if abs(left[2]-right[0]) > .001 or left[1::2] != right[1::2]:
                continue
            values[j-1] = values[j-1].rstrip() + ')'
            values[j] = ''
            left[2] = right[2]
            boxes[j] = None


def table(rows):
    def row_text(row):
        cells = (str('' if c is None else c).replace('|', r'\|').replace('\n', '<br>') for c in row)
        return '| ' + ' | '.join(cells) + ' |'
    if not rows:
        return ''
    return '\n'.join([row_text(rows[0]), row_text(['---'] * len(rows[0]))] + [row_text(r) for r in rows[1:]])


def page(n, text, **extra):
    return dict(number=n, text=text, **extra)


def output_image(im):
    out = io.BytesIO()
    im.save(out, format='PNG')
    return out.getvalue()


def ocr(im):
    def word(box, text, score):
        x1, y1, x2, y2 = box
        return dict(box=[max(0,x1/im.width),max(0,y1/im.height),min(1,x2/im.width),min(1,y2/im.height)], text=text, confidence=score)

    exe = shutil.which('tesseract')
    if exe:
        for lang in ('chi_sim+eng', 'eng'):
            result = subprocess.run([exe, 'stdin', 'stdout', '-l', lang, 'tsv'], input=output_image(im), capture_output=True, timeout=45)
            if result.returncode == 0:
                words = []
                for line in result.stdout.decode('utf8').splitlines()[1:]:
                    columns = line.split('	', 11)
                    if len(columns) < 12 or not columns[11].strip():
                        continue
                    x, y, w, h = map(int, columns[6:10])
                    words.append(word((x,y,x+w,y+h), columns[11], float(columns[10])/100))
                return words
    try:
        from rapidocr_onnxruntime import RapidOCR
        import numpy as np
    except ImportError:
        return []
    if not hasattr(ocr, 'engine'):
        ocr.engine = RapidOCR(intra_op_num_threads=2, inter_op_num_threads=1)
    rows, _ = ocr.engine(np.asarray(im.convert('RGB'))[:, :, ::-1])
    words = []
    for quad, text, score in rows or []:
        xs, ys = zip(*quad)
        words.append(word((min(xs), min(ys), max(xs), max(ys)), text, float(score)))
    return words


def scan_grid(im, words, retry=None, merged=None, issues=None, suspects=None):
    """Keep empty cells only where each boundary is visible."""
    import bisect
    try:
        import numpy as np
    except ImportError:
        return [], [], False
    mask = np.asarray(im.convert('L')) < 205

    def centers(profile):
        indices = np.flatnonzero(profile > 0.31)
        if not indices.size:
            return []
        groups = np.split(indices, np.flatnonzero(np.diff(indices) > 3) + 1)
        return [int(group.mean()) for group in groups if len(group) < 12]

    xs, ys = centers(mask.mean(0)), centers(mask.mean(1))
    if not (3 <= len(xs) <= 65 and 3 <= len(ys) <= 256):
        return [], [], False
    # 页眉线、脚注和密集文字可能满足投影阈值。只取左右表框同时贯穿的行段。
    def edge(image, line, start, end):
        return image[max(0, line-2):line+3, start:end].any(axis=0).mean()

    connected = [i for i,(top,bottom) in enumerate(zip(ys,ys[1:]))
                 if edge(mask.T,xs[0],top,bottom) >= .85 and edge(mask.T,xs[-1],top,bottom) >= .85]
    if len(connected) >= 2:
        first,last = connected[0],connected[-1]+1
        if edge(mask,ys[first],xs[0],xs[-1]) >= .85 and edge(mask,ys[last],xs[0],xs[-1]) >= .85:
            ys = ys[first:last+1]
    # 独立文本框也会产生行列投影，至少需要贯通的外框和两行。
    if len(connected) < 2 or any(edge(mask,y,xs[0],xs[-1]) < .85 for y in (ys[0],ys[-1])):
        return [], [], False
    if min(np.diff(xs)) < 9 or min(np.diff(ys)) < 9:
        return [], [], True

    merged = [] if merged is None else merged
    issues = [] if issues is None else issues
    def issue(row, col, reason):
        if [row,col] in issues or len(issues) >= 128:
            return
        issues.append([row,col])
        if suspects is not None:
            suspects.append(dict(row=row, column=col, reason=reason,
                                 box=[xs[col-1]/im.width,ys[row-1]/im.height,xs[col]/im.width,ys[row]/im.height]))

    covered = {}
    def boundary(vertical, index, part, ratio):
        if ratio >= .85:
            return
        r,c = (part,index) if vertical else (index,part)
        start = (r,c-1) if vertical else (r-1,c)
        # Only accept an absent internal edge if a recognized label spans it.
        axis, size = (xs, im.width) if vertical else (ys, im.height)
        across, height = (ys, im.height) if vertical else (xs, im.width)
        side = int(not vertical)
        spans = False
        if 0 < index < len(axis)-1 and ratio < .18 and start not in covered and (r,c) not in covered:
            for word in words:
                a,b = word['box'][side::2]
                u,v = word['box'][1-side::2]
                if (axis[index-1] <= a*size < axis[index]-3 and axis[index]+3 < b*size <= axis[index+1]
                        and across[part] <= u*height < v*height <= across[part+1]):
                    spans = True
                    break
        if not spans:
            issue(max(1,min(r+1,len(ys)-1)), max(1,min(c+1,len(xs)-1)), '表格边界不清')
            return
        region = (*start,r,c)
        covered[start] = covered[r,c] = region
        merged.append([n+1 for n in region])
    for i,x in enumerate(xs):
        for j,(top,bottom) in enumerate(zip(ys,ys[1:])):
            boundary(True,i,j,edge(mask.T,x,top,bottom))
    for i,y in enumerate(ys):
        for j,(left,right) in enumerate(zip(xs,xs[1:])):
            boundary(False,i,j,edge(mask,y,left,right))
    if issues:
        merged.clear()
        return [], [], True
    cells = [['' for _ in xs[1:]] for _ in ys[1:]]
    outside = []
    for item in words:
        left, top, right, bottom = item['box']
        col = bisect.bisect(xs, (left+right)*im.width/2)-1
        row = bisect.bisect(ys, (top+bottom)*im.height/2)-1
        if not (0 <= col < len(xs)-1 and 0 <= row < len(ys)-1):
            outside.append(item['text'])
            continue
        row,col,last_row,last_col = covered.get((row,col), (row,col,row,col))
        if (left*im.width < xs[col]-3 or right*im.width > xs[last_col+1]+3 or
                top*im.height < ys[row]-3 or bottom*im.height > ys[last_row+1]+3):
            issue(row+1,col+1,'文字跨格')
            return [], [], True
        cells[row][col] = (cells[row][col] + ' ' + item['text']).strip()
    uncertain = False
    retries = 0
    for row, (top, bottom) in enumerate(zip(ys, ys[1:])):
        for col, (left, right) in enumerate(zip(xs, xs[1:])):
            if (row,col) in covered:
                continue
            if not cells[row][col] and mask[top+3:bottom-3, left+3:right-3].mean() > 0.015:
                if retry and retries < 4:
                    from PIL import ImageOps
                    crop = im.crop((left+3,top+3,right-3,bottom-3))
                    # 局部重读与留白重试共享每页四次额度。坐标始终映射到原表格。
                    for pad in (0, 12):
                        if retries >= 4:
                            break
                        retries += 1
                        cut = ImageOps.expand(crop, pad, fill='white') if pad else crop
                        found = retry(cut)
                        if not found or any(v['confidence'] < .85 for v in found):
                            continue
                        mapped = []
                        for v in found:
                            x0,y0,x1,y1 = v['box']
                            x0, x1 = max(0,x0*cut.width-pad), min(crop.width,x1*cut.width-pad)
                            y0, y1 = max(0,y0*cut.height-pad), min(crop.height,y1*cut.height-pad)
                            if x0 >= x1 or y0 >= y1:
                                break
                            box = [(left+3+x0)/im.width, (top+3+y0)/im.height,
                                   (left+3+x1)/im.width, (top+3+y1)/im.height]
                            mapped.append(dict(v,box=box))
                        if len(mapped) == len(found):
                            cells[row][col] = ' '.join(v['text'] for v in mapped)
                            words.extend(mapped)
                            break
                if not cells[row][col]:
                    uncertain = True
                    issue(row+1,col+1,'文字无法确认')
    return cells, outside, uncertain


def straighten_grid(im):
    """Only rotate when both horizontal and vertical projections corroborate a grid."""
    try:
        import numpy as np
    except ImportError:
        return im, 0
    from PIL import Image
    sample = im.convert('L')
    sample.thumbnail((600,600))
    mask = np.asarray(sample) < 205
    if mask.mean() > .28 or mask.mean() < .005:
        return im, 0

    def score(angle):
        rotated = np.asarray(sample.rotate(angle, fillcolor=255)) < 205
        return min(float(np.partition(rotated.mean(axis), -3)[-3]) for axis in (0,1))

    if min(sample.size) < 48:
        return im, 0
    base = score(0)
    if base >= .4:
        return im, 0
    best, angle = max((score(a),a) for a in range(-8,9))
    best, angle = max((score(angle+d/4), angle+d/4) for d in range(-3,4))
    if best < .35 or best < base+.16:
        return im, 0
    corrected = im.rotate(angle, resample=Image.Resampling.BILINEAR, expand=True, fillcolor='white')
    return corrected, angle


def inverse_grid(im, source, angle):
    import math
    a = math.radians(angle)
    c, s = math.cos(a), math.sin(a)
    a, b = c*im.width/source.width, -s*im.height/source.width
    d, e = s*im.width/source.height, c*im.height/source.height
    return [a, b, (1-a-b)/2, d, e, (1-d-e)/2, 0, 0, 1]


def original_box(item, im, source, angle):
    a,b,c,d,e,f = inverse_grid(im, source, angle)[:6]
    points = []
    for u in item['box'][::2]:
        for v in item['box'][1::2]:
            points.append((a*u+b*v+c, d*u+e*v+f))
    xs, ys = zip(*points)
    item['box'] = [max(0,min(xs)), max(0,min(ys)), min(1,max(xs)), min(1,max(ys))]


def scan(n, im):
    if native_only:
        return page(n, '', source='scan', complex=True, review=True, geometry=dict(frame=n))
    source = im
    im, angle = straighten_grid(source)
    words = ocr(im)
    merged, issues, suspects = [], [], []
    rows, outside, uncertain = scan_grid(im, words, ocr if words else None, merged, issues, suspects)
    if angle:
        for item in words + suspects:
            original_box(item, im, source, angle)
    if rows:
        text = '\n'.join(outside + [table(rows)])
    else:
        text = '\n'.join(item['text'] for item in words)
    uncertain |= not words or any(item['confidence'] < 0.75 for item in words)
    return page(n, text, review=uncertain, complex=True, regions=words, tables=[rows] if rows else [],
                mergedRanges=merged, reviewCells=issues, suspects=suspects,
                geometry=dict(frame=n, deskew=angle, inverseGrid=inverse_grid(im, source, angle)))


def photo(data, render):
    from PIL import Image
    with contextlib.closing(Image.open(io.BytesIO(data))) as source:
        return photo_frames(source, render)


def photo_frames(source, render):
    from PIL import ImageOps
    count = getattr(source, 'n_frames', 1)
    if count > 128 or render > count:
        raise ValueError()
    pages = []
    for n in ([render] if render else range(1, count+1)):
        source.seek(n-1)
        if source.width * source.height > MAX_PIXELS:
            raise ValueError()
        orientation = source.getexif().get(274, 1)
        im = ImageOps.exif_transpose(source).convert('RGB')
        im.thumbnail((2200, 2200))
        if render:
            return output_image(im)
        if native_only and im.convert('L').getextrema()[0] == 255:
            pages.append(page(n, '', blank=True))
            continue
        item = scan(n, im)
        item['geometry'].update(orientation=orientation, pixels=list(im.size))
        pages.append(item)
    return pages


def table_images(number, table_index, item, values, pics, normalize):
    images = []
    for index, pic in enumerate(pics, 1):
        x, y, right, bottom = pic['bbox']
        x0, y0, x1, y1 = item.bbox
        if right <= x0 or bottom <= y0 or x >= x1 or y >= y1:
            continue
        hits = [(r,c) for r,row in enumerate(item.rows) for c,b in enumerate(row.cells)
                if b and b[0] <= x and b[1] <= y and right <= b[2] and bottom <= b[3]]
        if len(hits) != 1:
            return [], True
        r, c = hits[0]
        ref = f'wekbgo://page/{number}/image/{index}'
        images.append(dict(ref=ref, box=normalize(pic['bbox']), table=table_index, row=r+1, column=c+1))
    for img in images:
        r, c = img['row']-1, img['column']-1
        values[r][c] = (values[r][c] + ' ![](' + img['ref'] + ')').strip()
    return images, False


def pdf_margin(doc):
    from collections import Counter
    repeated = Counter()
    if len(doc) >= 3:
        for p in doc:
            h = p.cropbox.height
            repeated.update({(b[4].strip(), round(b[1]/h, 2)) for b in p.get_text('blocks')
                             if b[6] == 0 and (b[3] < .075*h or b[1] > .925*h) and 0 < len(b[4].strip()) <= 120})
    return {key for key, count in repeated.items() if count >= 3 and 2*count > len(doc)}


def pdf_lines(p, normalize, margins, bounds):
    from collections import Counter
    import pymupdf as pdf
    h = p.cropbox.height
    sizes = Counter()
    lines = []
    raw = p.get_text('rawdict', flags=pdf.TEXTFLAGS_RAWDICT & ~pdf.TEXT_PRESERVE_IMAGES)
    for block in raw['blocks']:
        if block['type'] != 0:
            continue
        label = '\n'.join(''.join(c['c'] for s in line['spans'] for c in s['chars']) for line in block['lines'])
        margin = (block['bbox'][3] < .075*h or block['bbox'][1] > .925*h) and (label.strip(), round(block['bbox'][1]/h, 2)) in margins
        for line in block['lines']:
            b = pdf.Rect(line['bbox'])
            if any(b in (area + (-2,-2,2,2)) for area in bounds):
                continue
            box = normalize(b)
            if box[0] >= box[2] or box[1] >= box[3]:
                continue
            chars = [c for span in line['spans'] for c in span['chars']]
            text = ''.join(c['c'] for c in chars)
            if not text.strip():
                continue
            size = round(max(s['size'] for s in line['spans']), 1)
            if not margin:
                sizes[size] += len(text)
            # Ten-thousandths of the displayed page keep character geometry compact.
            boxes = [[round(v*10000) for v in normalize(c['bbox'])] for c in chars]
            region = dict(text=text, box=box, characters=boxes, margin=margin)
            lines.append((b, size, region))
    body = sizes.most_common(1)[0][0] if sizes else 0
    headings = sorted((s for s in sizes if s >= 1.25*body), reverse=True)[:6]
    parts, regions = [], []
    for b, size, region in sorted(lines, key=lambda r: (r[0].y0,r[0].x0)):
        regions.append(region)
        if region['margin']:
            continue
        text = region['text'].strip()
        if size in headings and len(text) < 120:
            region['level'] = headings.index(size)+1
            text = '#' * region['level'] + ' ' + text
        parts.append((b, text))
    return parts, regions


def reading_order(parts, width, issues=None):
    # 按跨栏标题和垂直空白分段。每段只沿稳定的空白带拆栏，保留侧注所在的独立列。
    def band(rows, depth=0):
        if len(rows) < 4 or depth >= 3:
            return rows
        # 栏内小标题只切分本栏，先查找贯穿整个区段的栏间空白。
        by_x = sorted(rows, key=lambda r: r[0].x0)
        end = by_x[0][0].x1
        cuts = []
        for box, _ in by_x[1:]:
            gap = box.x0 - end
            if gap >= .035 * width:
                cuts.append((gap, (box.x0+end)/2))
            end = max(end, box.x1)
        for _, cut in sorted(cuts, reverse=True):
            left = [r for r in rows if r[0].x1 < cut]
            right = [r for r in rows if r[0].x0 > cut]
            if not left or not right or len(left)+len(right) != len(rows):
                continue
            if max(left[0][0].y0, right[0][0].y0) >= min(left[-1][0].y1, right[-1][0].y1):
                continue
            side = left if len(left) < len(right) else right
            if len(side) < 3:
                margin = max(r[0].x1 for r in side) < width*.17 or min(r[0].x0 for r in side) > width*.83
                if not margin or max(len(left), len(right)) < 3:
                    continue
                main = right if side is left else left
                return band(main, depth+1) + side
            return band(left, depth+1) + band(right, depth+1)
        for i, (_, text) in enumerate(rows):
            if text.startswith('# ') or text.startswith('##'):
                return band(rows[:i], depth+1) + [rows[i]] + band(rows[i+1:], depth+1)
        return rows
    result, rows = [], []
    for b, text in sorted(parts, key=lambda r: (r[0].y0, r[0].x0)):
        if rows and b.y0 - rows[-1][0].y1 > 3 * max(b.height, rows[-1][0].height):
            result.extend(band(rows))
            rows = []
        if b.width > width*.72 or (text.startswith('#') and b.x0 < width*.45 and b.x1 > width*.55):
            result.extend(band(rows))
            rows = []
            result.append((b,text))
        else:
            rows.append((b,text))
    ordered = result + band(rows)
    if len(ordered) != len(parts) and issues is not None:
        issues.append('阅读顺序不确定')
    return '\n'.join(text for _, text in ordered)


def open_pdfium(pdfium, data):
    try:
        return pdfium.PdfDocument(data)
    except pdfium.PdfiumError as exc:
        if exc.err_code == pdfium.raw.FPDF_ERR_PASSWORD:
            raise ValueError('PDF_PASSWORD') from exc
        raise


def render_pdfium(data, number):
    import pypdfium2 as pdfium
    from PIL import Image
    with open_pdfium(pdfium, data) as doc:
        if not 1 <= number <= len(doc) <= 2000:
            raise ValueError()
        with contextlib.closing(doc[number-1]) as source:
            width, height = source.get_size()
            if min(width,height) <= 0:
                raise ValueError()
            with contextlib.closing(source.render(scale=2100/max(width,height))) as bitmap:
                out = io.BytesIO()
                bitmap.to_pil().save(out, format='PNG')
                return out.getvalue()


def render_poppler(data, number):
    exe = shutil.which('pdftoppm')
    if not exe:
        raise ValueError('NEED_RENDERER')
    cmd = [exe, '-f', str(number), '-l', str(number), '-cropbox', '-scale-to', '2100', '-singlefile', '-png', '-']
    result = subprocess.run(cmd, input=data, capture_output=True, timeout=60)
    if result.returncode or not result.stdout.startswith(bytes.fromhex('89504e470d0a1a0a')):
        raise ValueError()
    return result.stdout


def pdf_info(data):
    from importlib import metadata
    try:
        import pymupdf
        with pymupdf.open(stream=data, filetype='pdf') as doc:
            if doc.needs_pass:
                raise ValueError('PDF_PASSWORD')
            count = len(doc)
    except ModuleNotFoundError:
        try:
            import pypdfium2 as pdfium
            with open_pdfium(pdfium, data) as doc:
                count = len(doc)
        except ImportError:
            from pypdf import PdfReader
            with contextlib.closing(PdfReader(io.BytesIO(data))) as doc:
                if doc.is_encrypted:
                    raise ValueError()
                count = len(doc.pages)
    if not 0 < count <= 2000:
        raise ValueError()
    versions = [sys.version, sys.executable, shutil.which('tesseract')]
    for module in ('pymupdf', 'pypdf', 'pypdfium2', 'rapidocr-onnxruntime', 'onnxruntime', 'pillow'):
        try:
            versions.append(module + metadata.version(module))
        except metadata.PackageNotFoundError:
            pass
    return dict(count=count, engine=versions)


def page_features(doc, number, source):
    if doc is None:
        resources = source.get('/Resources')
        objects = resources.get_object().get('/XObject') if resources else None
        return bool(objects), False, True, [], False
    with contextlib.closing(doc[number-1]) as sheet:
        width, height = sheet.get_size()
        from pypdfium2 import raw
        picture = body = False
        boxes, paths = [], 0
        horizontal = vertical = 0
        for obj in sheet.get_objects():
            left, bottom, right, top = obj.get_bounds()
            w, h = right-left, top-bottom
            if collect_figures and obj.type == raw.FPDF_PAGEOBJ_IMAGE:
                import ctypes
                def device(x,y):
                    a,b = ctypes.c_int(),ctypes.c_int()
                    if not raw.FPDF_PageToDevice(sheet,0,0,10000,10000,0,x,y,a,b):
                        raise ValueError()
                    return a.value/10000,b.value/10000
                x,y = device(left,top)
                xx,yy = device(right,bottom)
                boxes.append([min(x,xx),min(y,yy),max(x,xx),max(y,yy)])
            if obj.type == raw.FPDF_PAGEOBJ_IMAGE and w*h > width*height*.35:
                picture = True
            elif obj.type == raw.FPDF_PAGEOBJ_TEXT and top > height*.12 and bottom < height*.88:
                body = True
            elif not text_only and obj.type == raw.FPDF_PAGEOBJ_PATH:
                paths += 1
                horizontal += w > width*.1 and h < 4
                vertical += h > height*.1 and w < 4
        return picture, horizontal >= 3 and vertical >= 3, body, boxes, paths >= 5


def join_strips(boxes):
    # 部分 PDF 以连续条带存储照片，必须在过滤极小图块之前还原。
    groups = {}
    for i, (x, y, r, b) in enumerate(boxes):
        w, h = r-x, b-y
        if min(w, h) <= 0 or max(w, h) < 6*min(w, h):
            continue
        if w > h:
            key, start, end = (0, x, r), y, b
        else:
            key, start, end = (1, y, b), x, r
        groups.setdefault(key, []).append((start, end, i))
    merged = {}
    for (axis, left, right), strips in groups.items():
        strips.sort()
        start = 0
        for stop in range(1, len(strips)+1):
            a, end, _ = strips[stop-1]
            if stop < len(strips):
                pos, next_end, _ = strips[stop]
                if -.5*min(end-a, next_end-pos) <= pos-end <= .00025:
                    continue
            if stop-start >= 3:
                first = strips[start][0]
                indices = [row[2] for row in strips[start:stop]]
                merged.update(dict.fromkeys(indices))
                merged[min(indices)] = [first,left,end,right] if axis else [left,first,right,end]
            start = stop
    # Some PDFs tile full-page figures as a grid whose rows have different
    # heights or whose columns have different widths. Join only edge-connected
    # image objects whose combined coverage nearly fills one rectangle.
    parent = list(range(len(boxes)))
    def root(i):
        while parent[i] != i:
            parent[i] = parent[parent[i]]
            i = parent[i]
        return i
    def connect(a, b):
        a, b = root(a), root(b)
        if a != b:
            parent[b] = a
    for i, (x, y, r, bottom) in enumerate(boxes):
        for j in range(i):
            xx, yy, rr, bb = boxes[j]
            vertical = min(bottom, bb) - max(y, yy)
            horizontal = min(r, rr) - max(x, xx)
            edge_x = abs(x-rr) <= .012 or abs(r-xx) <= .012
            edge_y = abs(y-bb) <= .012 or abs(bottom-yy) <= .012
            if edge_x and vertical > .72*min(bottom-y, bb-yy) or edge_y and horizontal > .72*min(r-x, rr-xx):
                connect(i, j)
    components = {}
    for i, box in enumerate(boxes):
        components.setdefault(root(i), []).append((i, box))
    tiled = {}
    for cells in components.values():
        if len(cells) < 2:
            continue
        xs, ys = [box[0] for _, box in cells], [box[1] for _, box in cells]
        rs, bottoms = [box[2] for _, box in cells], [box[3] for _, box in cells]
        bounds = [min(xs), min(ys), max(rs), max(bottoms)]
        area = (bounds[2]-bounds[0])*(bounds[3]-bounds[1])
        coverage = sum((box[2]-box[0])*(box[3]-box[1]) for _, box in cells) / max(area, 1e-12)
        xs_span = max(rs)-min(xs)
        ys_span = max(bottoms)-min(ys)
        aligned_x = min(min(rs)-box[0] for _, box in cells) >= .985*xs_span
        aligned_y = min(min(bottoms)-box[1] for _, box in cells) >= .985*ys_span
        if coverage >= .91 and (len(cells) >= 4 or aligned_x or aligned_y):
            tiled[cells[0][0]] = bounds
            for i, _ in cells[1:]:
                tiled[i] = None
    merged.update(tiled)
    return [merged.get(i, box) for i, box in enumerate(boxes) if i not in merged or merged[i]]


def add_figures(item, boxes, vectors):
    if not collect_figures or item.get('blank'):
        return
    figures = []
    unique = {}
    for box in boxes:
        a,b,c,d = [min(1,max(0,x)) for x in box]
        location = tuple(round(v, 7) for v in (a,b,c,d))
        unique.setdefault(location, (a,b,c,d))
    for a,b,c,d in join_strips(list(unique.values())):
        area = (c-a)*(d-b)
        if c-a < .008 or d-b < .008 or area < .00035:
            continue
        if area > .83 or (item.get('source') == 'scan' and area > .35):
            vectors = True
            continue
        figures.append(dict(box=[a,b,c,d]))
    item.update(figures=figures, detect=vectors or item.get('source') == 'scan')


def pdf_captions(doc, number, item):
    # 只读图下窄带中独立的图注，不按 PDF 内部资源顺序分配编号。
    figures = item.get('figures')
    if not figures or len(figures) > 64 or item.get('source') == 'scan' or not item.get('text'):
        return
    with contextlib.closing(doc[number-1]) as sheet:
        if sheet.get_rotation() or sheet.get_bbox()[:2] != (0, 0):
            return
        width, height = sheet.get_size()
        with contextlib.closing(sheet.get_textpage()) as layer:
            for f in figures:
                x, _, right, bottom = f['box']
                if bottom >= .94 or right-x < .18:
                    continue
                others = [g['box'] for g in figures if g is not f]
                if any(b[1] < bottom+.06 and b[3] > bottom-.01 for b in others):
                    continue
                strip = layer.get_text_bounded(0, (1-bottom-.06)*height, width, (1-bottom)*height)
                lines = [line.strip() for line in strip.splitlines() if line.strip()]
                if len(lines) != 1 or len(lines[0]) > 240 or item['text'].count(lines[0]) != 1:
                    continue
                if re.match(r'^(?:附?图|fig(?:ure)?[.]?)\s*[A-Z]?\d+', lines[0], re.I):
                    f['caption'] = lines[0]


def pdf(data, render, emit, skip=''):
    if render:
        try:
            return render_pdfium(data, render)
        except (ModuleNotFoundError, ImportError):
            pass
    try:
        import pymupdf as pdf
    except ModuleNotFoundError:
        if render:
            return render_poppler(data, render)
        with contextlib.ExitStack() as stack:
            try:
                import pypdfium2 as pdfium
            except ImportError:
                from pypdf import PdfReader
                reader = stack.enter_context(contextlib.closing(PdfReader(io.BytesIO(data))))
                if reader.is_encrypted:
                    raise ValueError('PDF_PASSWORD')
                render_doc = None
                sources = reader.pages
            else:
                # 由阅读器判断能否直接打开，带权限标记的文件不一定需要打开密码。
                render_doc = stack.enter_context(open_pdfium(pdfium, data))
                sources = [None] * len(render_doc)
            if not 0 < len(sources) <= 2000:
                raise ValueError()
            for n, source in enumerate(sources, 1):
                if skip and skip[n-1] == '1':
                    emit(page(n, '', cached=True))
                    continue
                try:
                    if render_doc:
                        # 与渲染使用同一文字层，避免按异常字距构造整页空白。
                        with contextlib.closing(render_doc[n-1]) as sheet:
                            with contextlib.closing(sheet.get_textpage()) as layer:
                                text = layer.get_text_bounded().replace(chr(13), '').strip()
                    else:
                        text = source.extract_text().strip()
                    picture, grid, body, boxes, vectors = page_features(render_doc, n, source)
                    scanlike = not text or text.count(chr(65533))*5 > len(text) or (picture and (len(text) < 36 or not body))
                    if scanlike and render_doc:
                        with contextlib.closing(render_doc[n-1]) as sheet:
                            with contextlib.closing(sheet.render(scale=2100/max(sheet.get_size()))) as bitmap:
                                with bitmap.to_pil() as im:
                                    if im.convert('L').getextrema()[0] == 255:
                                        item = page(n, '', blank=True)
                                    else:
                                        item = scan(n, im)
                                        item['geometry'].update(pixels=list(im.size))
                                        item['source'] = 'scan'
                    else:
                        item = page(n, text, source='scan' if scanlike else 'mixed' if picture else 'table' if grid else 'native', complex=scanlike or picture or grid, review=scanlike)
                    add_figures(item,boxes,vectors)
                    if render_doc and item.get('figures'):
                        try:
                            pdf_captions(render_doc, n, item)
                        except (ValueError, RuntimeError):
                            pass  # 局部文字层异常时保留正文和图片。
                except (MemoryError, ModuleNotFoundError):
                    raise
                except subprocess.TimeoutExpired:
                    item = page(n, '', review=True, issue='识别超时')
                except Exception:
                    item = page(n, '', review=True, issue='页面解析失败')
                emit(item)
        return
    pdf.TOOLS.mupdf_display_errors(False)
    pdf.TOOLS.mupdf_display_warnings(False)
    with pdf.open(stream=data, filetype='pdf') as doc:
        return pdf_pages(pdf, doc, render, emit, skip)


def pdf_pages(pdf, doc, render, emit, skip):
    if doc.needs_pass:
        raise ValueError('PDF_PASSWORD')
    if len(doc) > 2000 or render > len(doc):
        raise ValueError()

    def png(p):
        zoom = 2100 / max(p.rect.width, p.rect.height)
        return p.get_pixmap(matrix=pdf.Matrix(zoom, zoom), alpha=False).tobytes('png')

    if render:
        return png(doc[render-1])
    margins = pdf_margin(doc)
    for n, p in enumerate(doc, 1):
        if skip and skip[n-1] == '1':
            emit(page(n, '', cached=True))
            continue
        try:
            item = pdf_page(pdf, p, n, margins, png)
            if collect_figures:
                boxes = []
                for pic in p.get_image_info():
                    r = pdf.Rect(pic['bbox']) * p.rotation_matrix & p.rect
                    boxes.append([r.x0/p.rect.width,r.y0/p.rect.height,r.x1/p.rect.width,r.y1/p.rect.height])
                add_figures(item, boxes, len(p.get_drawings()) >= 5)
        except (MemoryError, ModuleNotFoundError):
            raise
        except subprocess.TimeoutExpired:
            item = page(n, '', review=True, issue='识别超时')
        except Exception:
            item = page(n, '', review=True, issue='页面解析失败')
        emit(item)


def pdf_page(pdf, p, n, margins, png):
    text = p.get_text('text', sort=True).strip()
    rows = []
    regions = []
    rect = p.rect
    geometry = dict(frame=n, rotation=p.rotation, crop=list(p.cropbox),
                    scale=2100 / max(rect.width, rect.height), size=[rect.width, rect.height])
    images, layouts, bounds, review = [], [], [], False
    def normalize(box):
        b = pdf.Rect(box) * p.rotation_matrix & rect
        return [b.x0/rect.width, b.y0/rect.height, b.x1/rect.width, b.y1/rect.height]
    blocks = p.get_text('blocks', sort=True)
    if not text_only and text and len(text) < 50000 and hasattr(p, 'find_tables'):
        try:
            # 旋转页直接调用 find_tables 会重置裁剪框。先用文字层坐标检测，再按原方向投影。
            rotation = p.rotation
            if rotation:
                p.set_rotation(0)
            try:
                tables = p.find_tables().tables
            finally:
                if rotation:
                    p.set_rotation(rotation)
            pics = p.get_image_info() if tables else []
            for item in tables:
                values = [[v or '' for v in row] for row in item.extract()]
                if len(values) > 1 and len(values[0]) > 1:
                    media, conflict = table_images(n, len(rows)+1, item, values, pics, normalize)
                    review |= conflict
                    images.extend(media)
                    bounds.append(pdf.Rect(item.bbox))
                    cols = [b[0]/rect.width for b in item.rows[0].cells if b] if not p.rotation else []
                    above = [b[4].strip() for b in blocks if b[6] == 0 and b[4].strip()
                             and 0 <= item.bbox[1] - b[3] <= 36
                             and (b[4].strip(), round(b[1]/p.cropbox.height,2)) not in margins]
                    title = above[-1] if above else ''
                    cells = [[normalize(c) if c else None for c in row.cells] for row in item.rows]
                    if not rotation:
                        join_accounting_marks(values, cells)
                    layouts.append(dict(box=normalize(item.bbox), columns=cols, title=title, cells=cells))
                    rows.append(values)
        except (RuntimeError, ValueError, IndexError):
            pass
    scanned = not text or text.count('\ufffd') * 5 > len(text)
    large_image = native_only and any(pdf.Rect(pic['bbox']).get_area() > rect.get_area()*.35 for pic in p.get_image_info())
    if large_image and (len(text) < 36 or not any(b[6] == 0 and b[3] > rect.height*.12 and b[1] < rect.height*.88 for b in blocks)):
        scanned = True
    if scanned:
        from PIL import Image
        with contextlib.closing(Image.open(io.BytesIO(png(p)))) as im:
            if im.convert('L').getextrema()[0] == 255:
                return page(n, '', blank=True, geometry=geometry)
            item = scan(n, im)
            item['geometry'].update(geometry, pixels=list(im.size))
            return item
    parts, regions = pdf_lines(p, normalize, margins, bounds)
    parts.extend((b,table(r)) for b,r in zip(bounds, rows))
    if parts or regions:
        # 仅检查同一位置的重复字行，重复金额或相同列表项仍按实际坐标保留。
        positions = {(tuple(round(v,1) for v in b), s) for b,s in parts}
        review |= len(positions) != len(parts)
        issues = []
        text = reading_order(parts, p.cropbox.width, issues)
        review |= bool(issues)
    return page(n, text, source='mixed' if large_image else 'table' if rows else 'native', complex=bool(rows) or large_image, review=review, images=images, geometry=geometry,
                      regions=regions, tables=rows, tableLayouts=layouts)


def sheet_layout(rows, merges):
    from openpyxl.utils.cell import range_boundaries
    width = len(rows[0]) if rows else 0
    covered, depth = {}, 1
    for address in merges:
        left, top, right, bottom = range_boundaries(address)
        if not (1 <= left <= right <= width and 1 <= top <= bottom <= len(rows)):
            return dict(review=True)
        if top == 1 and right > left and bottom < len(rows):
            depth = max(depth, bottom + 1)
        for r in range(top, bottom+1):
            for c in range(left, right+1):
                if (r, c) in covered:
                    return dict(review=True)
                covered[r,c] = (top,left)
    if not merges:
        return {}
    headers = []
    inherited = {}
    for c in range(1,width+1):
        path = []
        for r in range(1,depth+1):
            y,x = covered.get((r,c),(r,c))
            title = rows[y-1][x-1]
            if title and (not path or path[-1] != title):
                path.append(title)
        headers.append(' / '.join(path))
    for (r,c),(y,x) in covered.items():
        if y > depth and r > y and c == x and not rows[r-1][c-1] and rows[y-1][x-1]:
            inherited.setdefault(r,{})[c] = rows[y-1][x-1]
    return dict(headers=headers, headerRows=depth, inherited=inherited)


def spreadsheet(data):
    import openpyxl
    book = openpyxl.load_workbook(io.BytesIO(data), data_only=True, read_only=True, keep_links=False)
    with contextlib.closing(book):
        yield from workbook_pages(book, data)


def workbook_pages(book, data):
    import xml.etree.ElementTree as ET
    budget = 500000
    for n, sheet in enumerate(book, 1):
        if (sheet.max_row or 0) * (sheet.max_column or 0) > budget:
            raise ValueError()
        rows, merges, cells = [], [], {}
        # Streaming openpyxl skips formulas in data_only mode and all merge metadata.
        with zipfile.ZipFile(io.BytesIO(data)) as z, z.open(sheet._worksheet_path) as src:
            for _, elem in ET.iterparse(src):
                if elem.tag.endswith('}mergeCell') and 'ref' in elem.attrib:
                    merges.append(elem.attrib['ref'])
                if elem.tag.endswith('}c'):
                    formula = elem.find('{*}f')
                    if formula is not None and elem.get('r'):
                        cells[elem.get('r')] = dict(formula=formula.text or '', cached=elem.findtext('{*}v') or '')
                    elem.clear()
                elif elem.tag.endswith('}row'):
                    elem.clear()
        for row in sheet.rows:
            budget -= len(row)
            if budget < 0:
                raise ValueError()
            values = []
            for cell in row:
                val = cell.value
                key = getattr(cell,'coordinate',None)
                fmt = cell.number_format or ''
                if key and (key in cells or (val is not None and fmt not in ('','General'))):
                    cells.setdefault(key,{}).update(raw='' if val is None else str(val), format=fmt)
                if val is None:
                    val = '未知（公式无缓存）' if key in cells else ''
                elif isinstance(val, (int,float)) and fmt.endswith('%'):
                    decimals = min(12, len(fmt.split('.')[1].rstrip('%'))) if '.' in fmt else 0
                    val = f'{val:.{decimals}%}'
                elif hasattr(val, 'strftime') and fmt.lower() in ('hh:mm','hh:mm:ss'):
                    val = val.strftime('%H:%M' if len(fmt)==5 else '%H:%M:%S')
                values.append(str(val))
            rows.append(values)
        figures = []
        if collect_figures:
            from openpyxl.utils import get_column_letter
            with zipfile.ZipFile(io.BytesIO(data)) as z:
                figures = sheet_figures(z, sheet._worksheet_path, get_column_letter)
        yield page(n, '# ' + sheet.title + '\n\n' + table(rows), figures=figures, sheet=sheet.title, tables=[rows], merged=merges, cells=cells, **sheet_layout(rows,merges))


def word_document(data):
    import docx
    try:
        return docx.Document(io.BytesIO(data))
    except KeyError:
        # A dangling picture reference prevents python-docx from opening any paragraph.
        import posixpath
        from lxml import etree
        path = 'word/_rels/document.xml.rels'
        repaired = io.BytesIO()
        with zipfile.ZipFile(io.BytesIO(data)) as source:
            rels = etree.fromstring(source.read(path), etree.XMLParser(resolve_entities=False, no_network=True))
            for rel in list(rels):
                target = posixpath.normpath(posixpath.join('word', rel.get('Target', ''))).lstrip('/')
                if rel.get('Type', '').endswith('/image') and target not in source.NameToInfo:
                    rels.remove(rel)
            with zipfile.ZipFile(repaired, 'w') as dest:
                for name in source.namelist():
                    dest.writestr(name, etree.tostring(rels) if name == path else source.read(name))
        return docx.Document(repaired)


def office(fmt, data):
    if fmt == 'xlsx':
        return spreadsheet(data)
    if fmt == 'docx':
        from docx.table import Table
        from docx.opc.constants import RELATIONSHIP_TYPE as RT
        doc = word_document(data)
        from docx.oxml.ns import qn
        text, tables, refs, blocks = [], [], [], []
        uncertain = set()
        def content(item, depth=0):
            if depth > 16:
                raise ValueError()
            if isinstance(item, Table):
                rows = []
                for row in item.rows:
                    if row.grid_cols_before or row.grid_cols_after or len(row.cells) != len(item.columns):
                        uncertain.add(len(blocks) + 1)
                    values = []
                    for cell in row.cells:
                        values.append('\n'.join(content(child,depth+1) for child in cell.iter_inner_content()))
                    rows.append(values)
                tables.append(rows)
                return table(rows)
            style = item.style.name if item.style else ''
            prefix = '#' * min(int(style[-1]), 6) + ' ' if style.startswith('Heading ') and style[-1].isdigit() else ''
            parts = [prefix]
            for node in item._p.iter():
                if node.tag == qn('w:t'):
                    parts.append(node.text or '')
                elif node.tag in (qn('w:br'),qn('w:tab')):
                    parts.append('\n' if node.tag == qn('w:br') else '\t')
                elif node.tag == qn('a:blip'):
                    rel = doc.part.rels.get(node.get(qn('r:embed')))
                    if rel is None or rel.is_external or rel.reltype != RT.IMAGE:
                        uncertain.add(len(blocks) + 1)
                        parts.append('[图片缺失]')
                    else:
                        name = str(rel.target_part.partname)
                        refs.append(name)
                        parts.append('![插图](attachment:' + name + ')')
            return ''.join(parts)
        offset = 0
        for item in doc.iter_inner_content():
            value = content(item)
            blocks.append([offset,offset+len(value)])
            offset += len(value) + 2
            text.append(value)
        return [page(1, '\n\n'.join(text), tables=tables, attachments=list(dict.fromkeys(refs)), blocks=blocks, reviewBlocks=sorted(uncertain))]
    import pptx
    deck = pptx.Presentation(io.BytesIO(data))
    pages = []
    for n, slide in enumerate(deck.slides, 1):
        parts, tables, refs, figures = [], [], [], []
        for shape in sorted(slide.shapes, key=lambda s: (s.top or 0, s.left or 0)):
            if shape.shape_type == 13:
                ref = shape._element.blip_rId
                if ref in slide.part.rels and not slide.part.rels[ref].is_external:
                    name = str(slide.part.rels[ref].target_part.partname)
                    if collect_figures:
                        x,y,w,h = shape.left,shape.top,shape.width,shape.height
                        figures.append(dict(resource=name,box=[x/deck.slide_width,y/deck.slide_height,(x+w)/deck.slide_width,(y+h)/deck.slide_height],
                                            crop=[shape.crop_left,shape.crop_top,1-shape.crop_right,1-shape.crop_bottom]))
                    refs.append(name)
                    parts.append('![插图](attachment:' + name + ')')
                else:
                    parts.append('[图片缺失]')
            if shape.has_text_frame and shape.text.strip():
                parts.append(('# ' if shape == slide.shapes.title else '') + shape.text)
            if shape.has_table:
                rows = [[cell.text for cell in row.cells] for row in shape.table.rows]
                tables.append(rows)
                parts.append(table(rows))
        pages.append(page(n, '\n\n'.join(parts), tables=tables, figures=figures, attachments=refs, blank=not parts))
    return pages


def legacy_bytes(fmt, data):
    exe = shutil.which('soffice')
    if not exe and sys.platform == 'win32':
        import os
        folder = Path(os.environ.get('ProgramFiles', 'C:/Program Files'))
        candidate = folder / 'LibreOffice' / 'program' / 'soffice.com'
        if candidate.is_file():
            exe = str(candidate)
    if not exe:
        raise ValueError('NEED_OFFICE')
    with tempfile.TemporaryDirectory() as work:
        folder = Path(work)
        src = folder / ('document.' + fmt)
        src.write_bytes(data)
        target = {'wps':'docx','et':'xlsx','ods':'xlsx','dps':'pptx'}.get(fmt,fmt+'x')
        try:
            subprocess.run([exe, '-env:UserInstallation=' + (folder / 'profile').as_uri(), '--headless', '--convert-to', target, '--outdir', work, str(src)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=90, check=True)
        except FileNotFoundError as exc:
            raise ValueError('NEED_OFFICE') from exc
        except subprocess.CalledProcessError as exc:
            raise ValueError('OFFICE_OUTPUT') from exc
        path = src.with_suffix('.' + target)
        if path.is_symlink() or not path.is_file() or path.stat().st_size > 128 << 20:
            raise ValueError('OFFICE_OUTPUT')
        converted = path.read_bytes()
        try:
            archive = zipfile.ZipFile(io.BytesIO(converted))
        except zipfile.BadZipFile as exc:
            raise ValueError('OFFICE_OUTPUT') from exc
        with archive as archive_file:
            required = {'docx':'word/document.xml', 'xlsx':'xl/workbook.xml', 'pptx':'ppt/presentation.xml'}
            if required[target] not in archive_file.NameToInfo or '[Content_Types].xml' not in archive_file.NameToInfo:
                raise ValueError('OFFICE_OUTPUT')
            entries = archive_file.infolist()
            if len(entries) > 10000 or sum(e.file_size for e in entries) > 256 << 20 or any(e.flag_bits & 1 or e.file_size > 64 << 20 for e in entries):
                raise ValueError('OFFICE_OUTPUT')
    return target, converted


def legacy(fmt, data):
    target, converted = legacy_bytes(fmt, data)
    try:
        yield from office(target, converted)
    except (ModuleNotFoundError, MemoryError, subprocess.TimeoutExpired):
        raise
    except Exception as exc:
        raise ValueError('OFFICE_OUTPUT') from exc


def markup(data, resolve=lambda src: None):
    from html.parser import HTMLParser
    from urllib.parse import quote
    parts, refs, tables, rows = [], [], [], []

    class Body(HTMLParser):
        hidden = {'script','style','template','iframe','object','nav'}
        skip = 0
        cell = None

        def write(self, s):
            (parts if self.cell is None else self.cell).append(s)

        def handle_starttag(self, tag, attrs):
            if tag in self.hidden:
                self.skip += 1
            if self.skip:
                return
            if tag == 'img':
                fields = dict(attrs)
                ref = resolve(fields.get('src') or '')
                if ref:
                    refs.append(ref)
                    self.write('![插图](attachment:' + quote(ref, safe='') + ')')
                else:
                    self.write('[' + (fields.get('alt') or '图片缺失') + ']')
            if tag in ('p','li','br','section','article','div'):
                self.write('\n')
            if tag in ('h1','h2','h3','h4','h5','h6'):
                self.write('\n' + '#' * int(tag[1]) + ' ')
            if tag == 'tr':
                rows.append([])
            if tag in ('td', 'th'):
                self.cell = []

        def handle_endtag(self, tag):
            if tag in self.hidden:
                self.skip = max(0,self.skip-1)
            if self.skip:
                return
            if tag in ('td','th') and self.cell is not None:
                if rows:
                    rows[-1].append(''.join(self.cell).strip())
                self.cell = None
            if tag == 'table' and rows:
                tables.append(rows.copy())
                parts.append('\n' + table(rows) + '\n')
                rows.clear()
            if tag in ('h1','h2','h3','h4','h5','h6'):
                self.write('\n')

        def handle_data(self, s):
            if not self.skip:
                self.write(s)

    body = Body()
    body.feed(data)
    body.close()
    return dict(text=''.join(parts).strip(), tables=tables, attachments=list(dict.fromkeys(refs)))


def web(fmt, data):
    if fmt in ('html','htm'):
        return [dict(number=1, **markup(data.decode('utf-8-sig')))]
    from email import policy
    from email.parser import BytesParser
    mail = BytesParser(policy=policy.default).parsebytes(data)
    body = None
    images = {}
    for i, part in enumerate(mail.walk()):
        if i > 10000:
            raise ValueError()
        if part.get_content_type() == 'text/html' and body is None:
            body = part.get_content()
        if part.get_content_maintype() == 'image':
            cid = part.get('Content-ID','').strip('<>')
            if cid:
                images['cid:' + cid] = 'part-' + str(i)
            if part.get('Content-Location'):
                images[part['Content-Location']] = 'part-' + str(i)
    if not body:
        raise ValueError()
    return [dict(number=1, **markup(body, images.get))]


def archive(fmt, data):
    import posixpath
    import xml.etree.ElementTree as ET
    from urllib.parse import unquote, urlsplit
    z = zipfile.ZipFile(io.BytesIO(data))
    if fmt == 'epub':
        def local(base, href):
            url = urlsplit(href)
            path = posixpath.normpath(posixpath.join(posixpath.dirname(base), unquote(url.path)))
            if not url.scheme and not url.netloc and not path.startswith(('/', '../')) and path in z.NameToInfo:
                return path
        package = ET.fromstring(z.read('META-INF/container.xml')).find('.//{*}rootfile').get('full-path')
        opf = ET.fromstring(z.read(package))
        items = {t.get('id'): local(package,t.get('href')) for t in opf.findall('.//{*}item')}
        pages = []
        for i, entry in enumerate(opf.findall('.//{*}itemref'),1):
            name = items.get(entry.get('idref'))
            if not name:
                raise ValueError('MISSING_CHAPTER')
            content = markup(z.read(name).decode('utf-8-sig'), lambda ref: local(name,ref))
            pages.append(dict(number=i, sheet=name, **content))
        return pages

    xml = 'content.json' not in z.namelist()
    sheets = ET.fromstring(z.read('content.xml')).findall('./{*}sheet') if xml else json.loads(z.read('content.json'))
    pages = []
    for n, sheet in enumerate(sheets,1):
        lines, topics, figures = [], [], []
        def outline(node, parents, ordinal):
            if len(parents) >= 64 or len(lines) >= 50000:
                raise ValueError()
            title = (node.findtext('./{*}title') if xml else node.get('title')) or ''
            ident = node.get('id') or str(ordinal)
            path = parents + [ident]
            topics.append(path)
            if collect_figures:
                image = node.find('.//{*}img') if xml else node.get('image')
                if image is not None:
                    src = image.get('src','') if not xml else next((v for k,v in image.attrib.items() if k.endswith('src')), '')
                    src = src.removeprefix('xap:')
                    if src in z.NameToInfo:
                        figures.append(dict(resource=src,caption=title,anchor='/'.join(path)))
            lines.append('  ' * len(parents) + '- ' + title)
            children = node.findall('./{*}children/{*}topics/{*}topic') if xml else node.get('children',{}).get('attached',[])
            for i,child in enumerate(children,1):
                outline(child,path,i)
        outline(sheet.find('./{*}topic') if xml else sheet['rootTopic'],[],1)
        title = sheet.findtext('./{*}title') if xml else sheet.get('title')
        pages.append(page(n,'\n'.join(lines), sheet=title or str(n), topics=topics, figures=figures))
    return pages


def parse(fmt, data, render):
    if fmt == 'pdf':
        return pdf(data, render, None)
    if fmt in ('docx','xlsx','pptx'):
        return office(fmt, data)
    if fmt in ('doc','xls','ppt','wps','et','ods','dps'):
        return legacy(fmt, data)
    if fmt in ('htm','html','mht','mhtml'):
        return web(fmt, data)
    if fmt in ('epub','xmind'):
        return archive(fmt, data)
    return photo(data, render)


def emit_page(item, send, batch):
    # 工作表保持原有页号与坐标，按行输出同一份 JSON 的连续片段。
    def encode(value):
        return json.dumps(value, ensure_ascii=False, allow_nan=False).encode('utf8')
    if not item.get('sheet') or not item.get('tables') or len(item['tables']) != 1 or len(item['tables'][0]) <= batch:
        send(b'P', encode(item))
        return
    rows = item.pop('tables')[0]
    send(b'C', encode(item)[:-1] + b',"tables":[[')
    for offset in range(0, len(rows), batch):
        data = encode(rows[offset:offset + batch])[1:-1]
        if offset + batch < len(rows):
            send(b'C', data + b',')
        else:
            send(b'P', data + b']]}')


def sheet_figures(z, sheet, col_name):
    import xml.etree.ElementTree as ET
    import posixpath
    def rels(src):
        folder,name = posixpath.split(src)
        rel = posixpath.join(folder,'_rels',name+'.rels')
        if rel not in z.NameToInfo:
            return {}
        return {r.get('Id'):posixpath.normpath(posixpath.join(folder,r.get('Target'))).lstrip('/')
                for r in ET.fromstring(z.read(rel)) if r.get('TargetMode') != 'External'}
    figures = []
    for drawing in rels(sheet).values():
        if not drawing.startswith('xl/drawings/') or drawing not in z.NameToInfo:
            continue
        images = rels(drawing)
        for item in ET.fromstring(z.read(drawing)):
            start = item.find('{*}from')
            if start is None:
                continue
            row = int(start.findtext('{*}row'))+1
            col = int(start.findtext('{*}col'))+1
            for pic in item.findall('.//{*}blip'):
                ref = images.get(next((v for k,v in pic.attrib.items() if k.endswith('}embed')),None))
                if ref in z.NameToInfo:
                    figures.append(dict(resource=ref,anchor=col_name(col)+str(row),row=row))
    return figures


def figure_image(request, data, page_number):
    # 使用实际可视页面的坐标。只接受库内原件字节或文档包内的资源名称。
    from PIL import Image, ImageOps
    import math
    _,fmt,coords,key = request.split(':')
    x,y,r,b = map(float,coords.split(','))
    if not (0 <= x < r <= 1 and 0 <= y < b <= 1):
        raise ValueError()
    resource = bytes.fromhex(key).decode('utf8').lstrip('/')
    if fmt in ('doc','xls','ppt','wps','et','ods','dps'):
        fmt,data = legacy_bytes(fmt,data)
    if fmt == 'pdf':
        try:
            import pypdfium2 as pdfium
            with open_pdfium(pdfium,data) as doc, contextlib.closing(doc[page_number-1]) as sheet:
                w,h = sheet.get_size()
                scale = min(4200/max(w,h), 3000/max(w*(r-x),h*(b-y)))
                with contextlib.closing(sheet.render(scale=scale)) as bmp:
                    im = bmp.to_pil().copy()
        except ImportError:
            import pymupdf
            with pymupdf.open(stream=data,filetype='pdf') as doc:
                page = doc[page_number-1]
                zoom = 4200/max(page.rect.width,page.rect.height)
                pix = page.get_pixmap(matrix=pymupdf.Matrix(zoom,zoom), alpha=False)
                im = Image.frombytes('RGB',(pix.width,pix.height),pix.samples)
    else:
        if resource:
            if fmt in ('mht','mhtml'):
                from email import policy
                from email.parser import BytesParser
                msg = BytesParser(policy=policy.default).parsebytes(data)
                data = next(p.get_payload(decode=True) for n,p in enumerate(msg.walk())
                            if resource == 'part-'+str(n) and p.get_content_maintype() == 'image')
            else:
                with zipfile.ZipFile(io.BytesIO(data)) as z:
                    if z.getinfo(resource).file_size > 64 << 20:
                        raise ValueError()
                    data = z.read(resource)
        with Image.open(io.BytesIO(data)) as pic:
            if fmt in ('tif','tiff','gif'):
                pic.seek(page_number-1)
            if pic.width*pic.height > MAX_PIXELS:
                raise ValueError()
            im = ImageOps.exif_transpose(pic).convert('RGBA')
    im = im.crop((int(im.width*x),int(im.height*y),math.ceil(im.width*r),math.ceil(im.height*b)))
    im.thumbnail((4200,4200))
    while True:
        out = output_image(im)
        if len(out) <= 12 << 20:
            return out
        im.thumbnail((im.width*3//4,im.height*3//4))


def read_document(fmt, data, render, send, emit):
    global native_only, text_only
    text_only = fmt == 'text-pdf'
    if text_only:
        fmt = 'native-pdf'
    native_only = fmt.startswith('native-')
    fmt = fmt.removeprefix('native-')
    with contextlib.redirect_stdout(io.StringIO()):
        if fmt == 'components':
            import importlib.util
            def available(name):
                try:
                    __import__(name)
                    return True
                except Exception:
                    return False
            emit(dict(pdf=available('pymupdf') or available('pypdf'),
                      render=available('pymupdf') or (available('pypdfium2') and available('PIL')) or bool(shutil.which('pdftoppm')),
                      ocr=bool(shutil.which('tesseract')) or available('rapidocr_onnxruntime'),
                      image=available('PIL'), vectors=available('onnxruntime') and available('tokenizers')))
        elif fmt.startswith('figure:'):
            send(b'I', figure_image(fmt, data, int(render)))
        elif fmt == 'pdfinfo':
            emit(pdf_info(data))
        elif fmt == 'pdf' and render.startswith('0'):
            pdf(data,0,emit,render[1:])
        else:
            result = parse(fmt,data,int(render))
            if isinstance(result,bytes):
                send(b'I',result)
            else:
                for item in result:
                    emit(item)


def serve():
    import struct
    import os
    batch = int(os.getenv('WEKBGO_SHEET_ROWS', '500'))
    if not 1 <= batch <= 10000:
        raise ValueError('WEKBGO_SHEET_ROWS')
    source, target = sys.stdin.buffer, sys.stdout.buffer
    target.write(b'WKR1')
    target.flush()
    while header := source.readline(4096):
        request, fmt, size, render = header.decode('ascii').split()
        if not 0 < int(size) <= 128 << 20:
            return
        data = source.read(int(size))
        if len(data) != int(size):
            return
        def send(kind, body):
            target.write(struct.pack('>IcI',int(request),kind,len(body)))
            target.write(body)
            target.flush()
        def emit(item):
            emit_page(item, send, batch)
        try:
            read_document(fmt, data, render, send, emit)
            send(b'E',b'')
        except MemoryError:
            send(b'X', b'READER_MEMORY')
        except subprocess.TimeoutExpired:
            send(b'X', b'READER_TIMEOUT')
        except subprocess.CalledProcessError:
            send(b'X', b'format')
        except ModuleNotFoundError as e:
            send(b'X',('missing ' + (e.name or '')).encode('utf8'))
        except Exception as e:
            code = str(e) if str(e) in ('PDF_PASSWORD','NEED_OFFICE','MISSING_CHAPTER','OFFICE_OUTPUT','NEED_RENDERER') else 'format'
            send(b'X',code.encode('ascii'))
        finally:
            del data


if __name__ == '__main__':
    serve()
