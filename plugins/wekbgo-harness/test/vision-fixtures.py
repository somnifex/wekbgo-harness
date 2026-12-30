"""为本地 DocLayNet 和 DSH 视觉测试生成固定样张。"""
import io
import os
import sys
from pathlib import Path

import pymupdf
from PIL import Image, ImageDraw, ImageFont

out = Path(sys.argv[1])
out.mkdir(exist_ok=True)
fonts = Path(os.environ['SystemRoot']) / 'Fonts'


def line(draw, x, y, text, size=23, bold=False):
    face = fonts / ('arialbd.ttf' if bold else 'arial.ttf')
    draw.text((x, y), text, 'black', ImageFont.truetype(str(face), size))


def grid(draw, x, y, rows):
    for i, row in enumerate(rows):
        for j, cell in enumerate(row):
            a, b = x + 200 * j, y + 54 * i
            draw.rectangle((a, b, a + 200, b + 54), fill='#ddd' if not i else 'white',
                           outline='black', width=2)
            line(draw, a + 12, b + 10, cell, 24, not i)


rows = [['Item', 'Count', 'Cost (USD)'], ['Pump', '2', '-48.20'], ['Valve', '', '96.10']]
image = Image.new('RGB', (680, 240), 'white')
grid(ImageDraw.Draw(image), 40, 40, rows)
image.save(out / 'table.png')

image = Image.new('RGB', (900, 1200), 'white')
image.save(out / 'blank.png')
draw = ImageDraw.Draw(image)
line(draw, 78, 88, 'Annual operations report', 54, True)
paragraph = ['The committee inspected the pressure relief system and inlet',
             'valves. Maintenance crews followed the approved procedures',
             'and recorded all operational changes. Readings were reviewed',
             'by the safety manager. Equipment inspections are complete.']
for top in [210, 850]:
    for i, text in enumerate(paragraph):
        line(draw, 78, top + 34 * i, text, 25)
line(draw, 78, 410, '1. Maintenance costs', 32, True)
grid(draw, 95, 496, rows + [['Tank', '5', '42.35'], ['Pipes', '9', '122.30']])
image.save(out / 'layout.png')

image = Image.new('RGB', (640, 220), 'white')
line(ImageDraw.Draw(image), 105, 70, 'E = mc²           (12)', 55)
image.save(out / 'formula.png')

image = Image.new('RGB', (660, 440), 'white')
draw = ImageDraw.Draw(image)
line(draw, 42, 18, 'Pressure (kPa)', 30, True)
line(draw, 476, 370, 'Time (s)', 28)
for i in range(4):
    y = 320 - i * 74
    line(draw, 45, y - 15, str(i * 10))
    draw.line((94, y, 590, y), 'gray')
    line(draw, 99 + i * 150, 335, str(i))
draw.line((106, 246, 256, 98, 406, 172, 556, 246), 'blue', 6)
line(draw, 402, 28, 'A', 24)
draw.line((440, 44, 525, 44), 'blue', 6)
image.save(out / 'chart.png')
image.save(out / 'chart.jpg', quality=92)
with pymupdf.open() as fixture:
    p = fixture.new_page(width=600, height=800)
    p.insert_text((40, 115),'Relief system training manual - pressure observations during equipment checks.')
    p.insert_image(pymupdf.Rect(60,150,540,470),filename=str(out/'chart.png'))
    p.insert_text((60,490),'Figure 1. Relief system pressure over time')
    fixture.save(out/'figure.pdf')
    with pymupdf.open() as detected:
        detected.insert_pdf(fixture)
        detected.insert_pdf(fixture)
        detected.save(out/'detected.pdf')
    with pymupdf.open() as scanned:
        page = scanned.new_page(width=600, height=800)
        page.insert_image(page.rect, stream=p.get_pixmap(matrix=pymupdf.Matrix(2,2)).tobytes('png'))
        scanned.save(out/'figure-scan.pdf')

image = Image.new('RGB', (920, 390), 'white')
draw = ImageDraw.Draw(image)
line(draw, 48, 20, 'Inspection notes', 36, True)
for x, lines in [(48, ['Intake [1]', 'Valve A open', 'Flow 24 L/min']),
                 (510, ['Outlet', 'Pump B off', 'Pressure 8 kPa'])]:
    for i, label in enumerate(lines):
        line(draw, x, 94 + 58 * i, label, 29, not i)
line(draw, 48, 325, '[1] Intake measured at noon.', 22)
image.save(out / 'columns.png')
draw.rectangle((114, 208, 194, 249), 'black')
image.save(out / 'hidden.png')

image = Image.open(out / 'formula.png')
ImageDraw.Draw(image).rectangle((210, 55, 296, 148), 'black')
image.save(out / 'ambiguous.png')

image = Image.new('RGB', (660, 440), 'white')
draw = ImageDraw.Draw(image)
line(draw, 35, 20, 'Pressure (kPa)', 28, True)
line(draw, 250, 370, 'Time (s)', 27)
draw.rectangle((435, 30, 465, 53), 'navy')
line(draw, 480, 22, 'Pump A', 26)
for i, height in enumerate([125, 193, 143]):
    x = 130 + i * 150
    draw.rectangle((x, 315 - height, x + 80, 315), 'navy')
    line(draw, x + 34, 322, str(i + 1))
draw.line((85, 80, 85, 315, 590, 315), 'black', 3)
image.save(out / 'bars.png')

with pymupdf.open() as doc:
    for page in (1, 2):
        sheet = doc.new_page(width=400, height=300)
        sheet.insert_text((40, 90), f'Inspection pump {page}', fontsize=22)
    doc.save(out / 'source.pdf')

with pymupdf.open() as doc:
    im = Image.new('RGB', (1600, 960), 'white')
    font = ImageFont.truetype(str(fonts / 'msyh.ttc'), 76)
    ImageDraw.Draw(im).text((120, 260), '压力容器安全检查', font=font, fill='black')
    data = io.BytesIO()
    im.save(data, format='PNG')
    sheet = doc.new_page(width=800, height=480)
    sheet.insert_image(sheet.rect, stream=data.getvalue())
    doc.save(out / 'scan.pdf')

# 生成多列金额表。列宽不等，等宽切分将穿过中间列。
with pymupdf.open() as doc:
    sheet = doc.new_page(width=1050, height=200)
    xs = [20, 180, 330, 490, 660, 810, 1030]
    data = [['Site', 'Units', 'Value (USD)', 'Rate', 'Year', 'Status'],
            ['Harbor', '12', '-48.20', '18%', '2025', 'Pending'],
            ['Valley', '', '96.10', '25%', '2026', 'Approved']]
    for x in xs:
        sheet.draw_line((x, 19), (x, 181))
    for i in range(4):
        sheet.draw_line((20, 19 + 54 * i), (1030, 19 + 54 * i))
    for row, values in enumerate(data):
        for x, value in zip(xs, values):
            sheet.insert_text((x + 14, 53 + 54 * row), value, fontsize=20)
    doc.save(out / 'wide.pdf')

with pymupdf.open(out / 'source.pdf') as doc, pymupdf.open(out / 'scan.pdf') as scan:
    doc.insert_pdf(scan, start_at=1)
    doc.insert_pdf(scan)
    doc.save(out / 'mix.pdf')

# 小标志、带长页眉的扫描页、空白页、矢量表格。
with pymupdf.open() as doc, pymupdf.open(out / 'scan.pdf') as scan, pymupdf.open(out / 'wide.pdf') as wide:
    sheet = doc.new_page(width=800, height=480)
    sheet.insert_text((100, 150), 'Service note')
    sheet.insert_image(pymupdf.Rect(10, 10, 45, 30), filename=str(out / 'bars.png'))
    doc.insert_pdf(scan)
    doc[1].insert_text((10, 25), 'Example inspection manual - header repeated across all pages')
    doc.new_page()
    doc.insert_pdf(wide)
    doc.save(out / 'features.pdf')
