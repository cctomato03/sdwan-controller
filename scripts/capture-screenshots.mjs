/**
 * 前端页面截图采集（零依赖，使用 CDP 驱动本机 Chrome/Edge）
 *
 * 用途：为《SD-WAN 系统功能验收测试手册》批量生成前台页面截图。
 *
 * 用法：
 *   node scripts/capture-screenshots.mjs [baseUrl] [outDir] [username] [password]
 *   AGENT_URL=http://10.77.0.11:8181 node scripts/capture-screenshots.mjs
 *
 * 默认：baseUrl=http://10.77.0.10:8090  outDir=<主仓库>/docs/screenshots
 *       （截图统一存放在主仓库 docs/screenshots/，与验收手册的图片引用一致；
 *        子工程内不单独维护 docs/；输出目录按脚本自身位置解析）
 *
 * 环境变量：
 *   E2E_BROWSER      浏览器可执行文件路径
 *   SHOT_WIDTH       视口宽度，默认 1600
 *   SHOT_HEIGHT      视口高度，默认 1000
 *   SHOT_WAIT        每个页面等待渲染毫秒，默认 2500
 */
import { spawn } from 'node:child_process'
import { mkdtempSync, rmSync, existsSync, mkdirSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const baseUrl = (process.argv[2] || 'http://10.77.0.10:8090').replace(/\/$/, '')
// 默认输出到主仓库 docs/screenshots/（相对本脚本位置解析，与从哪个目录执行无关）
const repoRoot = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const outDir = resolve(process.argv[3] || join(repoRoot, 'docs/screenshots'))
const username = process.argv[4] || 'admin'
const password = process.argv[5] || process.env.E2E_ADMIN_PASSWORD || 'Admin@123456'
const CDP_PORT = 9344
const WIDTH = Number(process.env.SHOT_WIDTH || 1600)
const HEIGHT = Number(process.env.SHOT_HEIGHT || 1000)
const WAIT = Number(process.env.SHOT_WAIT || 2500)

const BROWSERS = [
  process.env.E2E_BROWSER,
  '/usr/bin/google-chrome',
  '/usr/bin/google-chrome-stable',
  '/usr/bin/chromium',
  '/usr/bin/chromium-browser',
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
].filter(Boolean)

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

class CDP {
  constructor(ws) {
    this.ws = ws
    this.id = 0
    this.pending = new Map()
    ws.addEventListener('message', (ev) => this.onMessage(JSON.parse(ev.data)))
  }
  onMessage(msg) {
    if (msg.id && this.pending.has(msg.id)) {
      const { resolve, reject } = this.pending.get(msg.id)
      this.pending.delete(msg.id)
      msg.error ? reject(new Error(JSON.stringify(msg.error))) : resolve(msg.result)
    }
  }
  send(method, params = {}) {
    const id = ++this.id
    this.ws.send(JSON.stringify({ id, method, params }))
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject }))
  }
  async eval(expression) {
    const r = await this.send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true })
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.text)
    return r.result?.value
  }
}

async function connect() {
  for (let i = 0; i < 60; i++) {
    try {
      const list = await (await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`)).json()
      const page = list.find((t) => t.type === 'page')
      if (page?.webSocketDebuggerUrl) {
        const ws = new WebSocket(page.webSocketDebuggerUrl)
        await new Promise((res, rej) => {
          ws.addEventListener('open', res, { once: true })
          ws.addEventListener('error', rej, { once: true })
        })
        return new CDP(ws)
      }
    } catch {
      /* 等待浏览器就绪 */
    }
    await sleep(300)
  }
  throw new Error('无法连接浏览器调试端口')
}

/** 页面清单：hash 路由 → 输出文件名 */
const PAGES = [
  { hash: '#/dashboard', name: '00-dashboard', desc: '工作台' },
  { hash: '#/sdwan/network', name: '01-network', desc: '虚拟网络管理' },
  { hash: '#/sdwan/subnet', name: '02-subnet', desc: '子网管理' },
  { hash: '#/sdwan/node', name: '03-node', desc: '节点管理' },
  { hash: '#/sdwan/cert', name: '04-cert', desc: '证书管理' },
  { hash: '#/sdwan/policy', name: '05-policy', desc: '策略管理' },
  { hash: '#/sdwan/config', name: '06-config', desc: '配置下发' },
  { hash: '#/sdwan/session', name: '07-session', desc: '会话管理' },
  { hash: '#/sdwan/audit', name: '08-audit', desc: '审计日志' },
  { hash: '#/sdwan/ha', name: '09-ha', desc: '高可用管理' },
  { hash: '#/sdwan/inventory', name: '10-inventory', desc: '设备台账' },
  { hash: '#/sdwan/model', name: '11-model', desc: '设备型号' },
  { hash: '#/sdwan/warehouse', name: '12-warehouse', desc: '仓库管理' },
  { hash: '#/sdwan/project', name: '13-project', desc: '项目管理' },
  { hash: '#/sdwan/traffic', name: '14-traffic', desc: '流量采集' }
]

async function main() {
  const browser = BROWSERS.find((p) => existsSync(p))
  if (!browser) throw new Error('未找到 Chrome/Edge，可通过 E2E_BROWSER 指定')
  mkdirSync(outDir, { recursive: true })

  const profile = mkdtempSync(join(tmpdir(), 'wb-shot-'))
  const child = spawn(
    browser,
    [
      '--headless=new',
      '--disable-gpu',
      '--no-sandbox',
      '--disable-dev-shm-usage',
      '--hide-scrollbars',
      '--no-first-run',
      '--no-default-browser-check',
      `--window-size=${WIDTH},${HEIGHT}`,
      `--remote-debugging-port=${CDP_PORT}`,
      `--user-data-dir=${profile}`,
      'about:blank'
    ],
    { stdio: ['ignore', 'ignore', 'pipe'] }
  )
  child.stderr.on('data', (d) => process.stderr.write('[chrome] ' + d))
  child.on('exit', (c, s) => console.log('chrome exit', c, s))

  try {
    const cdp = await connect()
    await cdp.send('Runtime.enable')
    await cdp.send('Page.enable')
    await cdp.send('Network.enable')
    await cdp.send('Emulation.setDeviceMetricsOverride', {
      width: WIDTH,
      height: HEIGHT,
      deviceScaleFactor: 2,
      mobile: false
    })

    console.log(`==> 打开登录页 ${baseUrl}/#/auth/login`)
    await cdp.send('Page.navigate', { url: `${baseUrl}/#/auth/login` })
    await sleep(4000)
    await cdp.send('Page.captureScreenshot', { format: 'png' }).then((r) =>
      writeFileSync(join(outDir, '00-login.png'), Buffer.from(r.data, 'base64'))
    )

    // 拖拽滑块校验（开启时需拖到底才能提交）
    const rects = await cdp.eval(`(() => {
      const box = document.querySelector('.drag_verify')
      const handler = document.querySelector('.dv_handler')
      if (!box || !handler) return null
      const b = box.getBoundingClientRect(), h = handler.getBoundingClientRect()
      return { bx: b.x, by: b.y, bw: b.width, bh: b.height, hx: h.x, hy: h.y, hw: h.width, hh: h.height }
    })()`)
    if (rects) {
      const startX = rects.hx + rects.hw / 2
      const startY = rects.hy + rects.hh / 2
      const endX = rects.bx + rects.bw - 4
      await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x: startX, y: startY, button: 'left', clickCount: 1 })
      const steps = 12
      for (let i = 1; i <= steps; i++) {
        await cdp.send('Input.dispatchMouseEvent', {
          type: 'mouseMoved',
          x: startX + ((endX - startX) * i) / steps,
          y: startY,
          button: 'left',
          buttons: 1
        })
        await sleep(30)
      }
      await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x: endX, y: startY, button: 'left', clickCount: 1 })
      await sleep(600)
    }

    const filled = await cdp.eval(`(() => {
      const setVal = (el, v) => {
        const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value').set
        setter.call(el, v)
        el.dispatchEvent(new Event('input', { bubbles: true }))
        el.dispatchEvent(new Event('change', { bubbles: true }))
      }
      const inputs = [...document.querySelectorAll('input')]
      const byPh = (t) => inputs.find((i) => (i.placeholder || '').includes(t))
      const u = byPh('账号'), p = byPh('密码')
      if (!u || !p) return 'missing-input'
      setVal(u, ${JSON.stringify(username)})
      setVal(p, ${JSON.stringify(password)})
      const btn = [...document.querySelectorAll('button')].find((b) => (b.innerText || '').replace(/\\s+/g, '').includes('登录'))
      if (!btn) return 'missing-button'
      btn.click()
      return 'submitted'
    })()`)
    console.log(`    登录表单: ${filled}`)

    // 等待跳转到 dashboard
    let ok = false
    for (let i = 0; i < 40; i++) {
      await sleep(500)
      const h = (await cdp.eval('location.hash')) || ''
      if (h.includes('/dashboard')) {
        ok = true
        break
      }
    }
    if (!ok) throw new Error('登录后未跳转到首页（请确认账号密码与 captcha 开关）')
    console.log('==> 登录成功')

    for (const p of PAGES) {
      console.log(`==> 截图 ${p.desc} (${p.hash})`)
      await cdp.send('Page.navigate', { url: `${baseUrl}/${p.hash}` })
      await sleep(WAIT)
      const shot = await cdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false })
      const file = join(outDir, `${p.name}.png`)
      writeFileSync(file, Buffer.from(shot.data, 'base64'))
      console.log(`    已保存 ${file}`)
    }

    const agentUrl = (process.env.AGENT_URL || '').replace(/\/$/, '')
    if (agentUrl) {
      console.log(`==> 截图 Agent 本地管理页 (${agentUrl})`)
      await cdp.send('Page.navigate', { url: `${agentUrl}/#/auth/register-device` })
      await sleep(WAIT)
      const title = await cdp.eval('document.title')
      if (!title) throw new Error('Agent 页面未加载，请检查 AGENT_URL 与节点本地 Web 服务')
      const shot = await cdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false })
      const file = join(outDir, '15-agent-registration.png')
      writeFileSync(file, Buffer.from(shot.data, 'base64'))
      console.log(`    已保存 ${file}`)
    }

    const agentShots = process.env.AGENT_URL ? 1 : 0
    console.log(`\n完成，共 ${PAGES.length + 1 + agentShots} 张截图，输出目录：${outDir}`)
  } finally {
    child.kill()
    await sleep(500)
    try {
      rmSync(profile, { recursive: true, force: true })
    } catch {
      /* ignore */
    }
  }
}

main().catch((e) => {
  console.error('截图失败:', e.message)
  process.exit(1)
})
