import { createRequire } from 'node:module'
import { readFileSync, mkdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import pkg from '../plugins/wekbgo-harness/package.json' with { type: 'json' }

const root = resolve(import.meta.dirname, '..')
const { marked } = createRequire(join(root, 'frontend/package.json'))('marked')
const { chromium } = createRequire(import.meta.url)('playwright-core')
const name = `${pkg.name}-user-guide-${pkg.version}`
const output = resolve(process.argv[2] || join(root, 'build', pkg.name))
const source = readFileSync(join(root, 'docs/harness/user-guide.md'), 'utf8').replaceAll('\r\n', '\n')
const [intro, ...chapters] = source.split(/^## /m)
if (!intro.includes('插件 ' + pkg.version) || !source.includes(pkg.name + '-' + pkg.version + '.tgz')) {
  throw new Error('请同步手册中的插件版本和安装包文件名')
}

const toc = chapters.map((chapter, i) =>
  `<a href="#s${i + 1}"><b>${String(i + 1).padStart(2, '0')}</b>${chapter.split('\n')[0]}</a>`).join('')
const contents = [intro, ...chapters.map(chapter => '## ' + chapter)].map((chapter, i) => {
  const body = marked.parse(chapter).replace(/<img src="[.][.]\/images\/harness-user\/([a-z-]+[.]png)" alt="([^"]*)">/g,
    (_, file, alt) => {
      const png = readFileSync(join(root, 'docs/images/harness-user', file))
      // 手册截图按 1.5 倍像素密度采集。窄对话框按原始显示尺寸排版。
      const width = Math.round(png.readUInt32BE(16) / 1.5)
      return `<img src="data:image/png;base64,${png.toString('base64')}" alt="${alt}" width="${width}">`
    })
  return `<section id="s${i}">${body}${i ? '' : '<nav aria-label="目录">' + toc + '</nav>'}</section>`
}).join('\n')
const html = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>WeKBGo-Harness 用户手册 · ${pkg.version}</title>
<style>
*{box-sizing:border-box}
body{margin:0;background:#f4f7f6;color:#263b37;font:16px/1.75 'Microsoft YaHei',system-ui,sans-serif;overflow-wrap:anywhere}
main{max-width:984px;margin:auto;background:white;padding:0 clamp(18px,5vw,60px)}
section{padding:44px 0;border-top:1px solid #cbdcd6;counter-increment:chapter}
section:first-child{counter-increment:none;border:none}main{counter-reset:chapter}
h1,h2,h3{margin:0 0 .65em;line-height:1.4;color:#1f3633}h1{font-size:2.2em}h2{font-size:1.75em}h3{font-size:1.2em;margin-top:1em}
h1+p{font-weight:600;color:#416b62}h2:before{content:counter(chapter,decimal-leading-zero);font-size:.76em;margin-right:.7em;color:#46756a}
a{color:#245f53;text-underline-offset:3px}a:hover{text-decoration-thickness:2px}
nav{display:grid;grid-template-columns:repeat(2,1fr);gap:0 2em;margin-top:2em}
nav a{padding:.55em 0;border-bottom:1px solid #dce6e2;text-decoration:none}nav b{margin-right:1em;color:#46756a}
p,ul,ol,table,pre,blockquote{margin:0 0 1em}ol,ul{padding-left:1.5em}li+li{margin-top:.42em}li::marker{color:#2f6259;font-weight:bold}
pre,blockquote{background:#f1f6f4;padding:1em;border-left:3px solid #417566}blockquote p{margin:0}
code{font: .93em/1.55 Consolas,monospace;background:#edf3f1;padding:.1em .2em}pre code{padding:0;background:none;white-space:pre-wrap;word-break:break-all}
table{border-collapse:collapse;width:100%;font-size:.95em}td,th{text-align:left;padding:.55em .65em;border-bottom:1px solid #dce6e2;vertical-align:top}th{background:#e5efec}td:first-child{width:24%}
p:has(>img){text-align:center}img{max-width:100%;height:auto;vertical-align:middle;outline:1px solid #d7e3df;border-radius:5px}
p:has(img):has(+p img),p:has(img)+p:has(img){display:inline-block;width:48%;vertical-align:middle}
p:has(img):has(+p img){margin-right:2%}
@media screen and (max-width:650px){
 body{font-size:15px}section{padding:28px 0}h1{font-size:clamp(21px,6.3vw,30px);word-break:keep-all}h1+p{font-size:13px;text-wrap:balance}
 nav{grid-template-columns:1fr}td:first-child{width:28%}
 p:has(img):has(+p img),p:has(img)+p:has(img){display:block;width:auto;margin-right:0}
}
@page{size:A4;margin:18mm 17mm 17mm}
@media print{
 body{background:white;font-size:10.5pt;line-height:1.62;print-color-adjust:exact}
 main,section{padding:0;border:none}section+section{break-before:page}
 h1{font-size:26pt}h2{font-size:19pt}a{color:#245f53}
 img{max-height:89mm;object-fit:contain;width:auto}
 section:has(img[alt*="关闭已修改"]) img,section:has(img[alt*="BGE"]) img{max-height:74mm}
 p:has(>img){break-inside:avoid}
 td,th{padding:.47em .6em}tr,pre,blockquote{break-inside:avoid}
}
</style></head><body><main>${contents}</main></body></html>`

mkdirSync(output, { recursive: true })
const web = join(output, name + '.html')
writeFileSync(web, html)
const browser = await chromium.launch({ channel: 'chrome', headless: true })
try {
  const page = await browser.newPage()
  await page.goto(pathToFileURL(web).href)
  const complete = await page.evaluate(() => document.images.length > 0 &&
    [...document.images].every(img => img.src.startsWith('data:image/png;') && img.naturalWidth > 0))
  if (!complete) throw new Error('手册截图未完整内嵌')
  await page.pdf({
    path: join(output, name + '.pdf'), format: 'A4', preferCSSPageSize: true,
    printBackground: true, outline: true, tagged: true, displayHeaderFooter: true,
    headerTemplate: '<span></span>',
    footerTemplate: `<div style="margin:0 17mm;width:100%;display:flex;justify-content:space-between;border-top:1px solid #dce6e2;padding-top:5px;color:#416b62;font:10px sans-serif">
      <span>WeKBGo-Harness · ${pkg.version}</span><span><span class="pageNumber"></span> / <span class="totalPages"></span></span></div>`,
  })
  console.log(`已生成 ${web} 和 PDF，共 ${chapters.length} 节，${await page.locator('img').count()} 张截图`)
} finally {
  await browser.close()
}
