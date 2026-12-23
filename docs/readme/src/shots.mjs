// Every README image, captured from the running product. Run it with `make shots`.
//
// The rule (docs/readme/IDENTITY.md): each image is the real interface of `vesper demo`,
// straight on and pixel for pixel. Nothing is drawn over it and nothing is put behind it.
// The only work done on a capture is the frame GitHub's page needs: rounded corners and a
// one-pixel border in GitHub's own border colour, with everything outside them transparent.
//
//   node docs/readme/src/shots.mjs              every image
//   node docs/readme/src/shots.mjs hero phone   only these
//
// Needs bin/vesper (make), ImageMagick 7 (magick) and the playwright package from this
// folder's package.json with its Chromium (`npx playwright install chromium`), or any
// Chrome named in CHROME=/path/to/chrome.
import { execFileSync, spawn } from 'node:child_process'
import { mkdtempSync, rmSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { chromium } from 'playwright'

const HERE = dirname(fileURLToPath(import.meta.url))
const OUT = resolve(HERE, '..')
const BIN = resolve(process.env.BIN || join(HERE, '../../../bin/vesper'))

// The demo's clock is held still, so the same commit always gives the same picture.
const AT = '2026-03-10T10:42:00Z'
// One `vesper demo` for each scenario a picture needs.
const SCENARIOS = { calm: 18301, incident: 18303, blind: 18304 }
const BORDER = { dark: '#30363d', light: '#d0d7de' } // GitHub's border colour in each theme

// Each image is one viewport. The heights are chosen so an edge falls between two rows, not
// through one. `clip` keeps a part of the viewport (CSS px) where a part makes the point, and
// `from` scrolls the page first, until the section with that heading is at the top.
const DESKTOP = { width: 1180, scale: 2, radius: 10 }
const PHONE = { width: 390, scale: 3, radius: 28 }
const SHOTS = {
  hero: { scenario: 'incident', route: '', query: 'since=9h', ...DESKTOP, height: 806 },
  calm: { scenario: 'calm', route: '', query: 'since=9h', ...DESKTOP, height: 790, clip: { x: 240, y: 0, width: 940, height: 281 } },
  service: { scenario: 'incident', route: 'services/immich', ...DESKTOP, height: 800 },
  backups: { scenario: 'calm', route: 'backups', ...DESKTOP, height: 602, from: 'Nightly runs' },
  phone: { scenario: 'blind', route: '', query: 'since=9h', ...PHONE, height: 860, phone: true },
}
const QUALITY = 92 // lossy WebP with sharp chroma: the sky's fine grain makes a lossless file four times the size

const only = process.argv.slice(2)
const names = only.length ? only : [...Object.keys(SHOTS), 'social']
for (const n of names) if (n !== 'social' && !SHOTS[n]) throw new Error(`no such image: ${n}`)

const tmp = mkdtempSync(join(tmpdir(), 'vesper-shots-'))
const servers = Object.entries(SCENARIOS).map(([scenario, port]) =>
  spawn(BIN, ['demo', '-scenario', scenario, '-at', AT, '-listen', `127.0.0.1:${port}`], { stdio: 'ignore' }))
const browser = await chromium.launch(process.env.CHROME ? { executablePath: process.env.CHROME } : {})

try {
  await Promise.all(Object.values(SCENARIOS).map(up))
  for (const name of names) {
    if (name === 'social') { await social(); continue }
    for (const theme of ['dark', 'light']) {
      const png = join(tmp, `${name}-${theme}.png`)
      await capture(SHOTS[name], theme, png)
      frame(png, join(OUT, `${name}-${theme}.webp`), SHOTS[name], theme)
    }
  }
} finally {
  await browser.close()
  for (const s of servers) s.kill()
  rmSync(tmp, { recursive: true, force: true })
}

/** Waits until a demo server answers. */
async function up(port) {
  for (let i = 0; i < 50; i++) {
    try { if ((await fetch(`http://127.0.0.1:${port}/healthz`)).ok) return } catch { /* not yet */ }
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error(`vesper demo did not start on port ${port} (is ${BIN} built?)`)
}

/** One straight capture of the viewport. `?shot` makes the page draw one still frame. */
async function capture(shot, theme, file) {
  const context = await browser.newContext({
    viewport: { width: shot.width, height: shot.height }, deviceScaleFactor: shot.scale, colorScheme: theme,
    timezoneId: 'UTC', locale: 'en-GB', reducedMotion: 'reduce', isMobile: !!shot.phone, hasTouch: !!shot.phone,
  })
  const page = await context.newPage()
  const query = ['shot', shot.query].filter(Boolean).join('&')
  await page.goto(`http://127.0.0.1:${SCENARIOS[shot.scenario]}/?${query}#/${shot.route}`, { waitUntil: 'networkidle' })
  await page.evaluate(() => document.fonts.ready)
  if (shot.from) {
    await page.evaluate((title) => {
      const heading = [...document.querySelectorAll('h2')].find((h) => h.textContent.trim() === title)
      if (!heading) throw new Error(`no section called ${title}`)
      window.scrollTo(0, heading.getBoundingClientRect().top + window.scrollY - 28)
    }, shot.from)
  }
  await page.waitForTimeout(400) // the day lines draw in once
  await page.screenshot({ path: file, clip: shot.clip })
  await context.close()
}

/** Rounds the corners, draws the border inside the edge, and writes the WebP. */
function frame(png, out, shot, theme) {
  const box = shot.clip ?? shot
  const w = box.width * shot.scale, h = box.height * shot.scale
  const r = shot.radius * shot.scale, b = shot.scale // one CSS pixel
  const inset = b / 2
  execFileSync('magick', [png,
    '(', '-size', `${w}x${h}`, 'xc:black', '-fill', 'white', '-draw', `roundrectangle 0,0 ${w - 1},${h - 1} ${r},${r}`, ')',
    '-alpha', 'off', '-compose', 'CopyOpacity', '-composite',
    '(', '-size', `${w}x${h}`, 'xc:none', '-fill', 'none', '-stroke', BORDER[theme], '-strokewidth', String(b),
    '-draw', `roundrectangle ${inset},${inset} ${w - 1 - inset},${h - 1 - inset} ${r - inset},${r - inset}`, ')',
    '-compose', 'Over', '-composite',
    '-strip', '-quality', String(QUALITY), '-define', 'webp:use-sharp-yuv=true', '-define', 'webp:method=6', out])
  report(out)
}

/** The 1280x640 preview: the ground colour, the name, the promise and one capture. */
async function social() {
  const shot = join(tmp, 'social-shot.png')
  await capture({ ...SHOTS.hero, width: 760, height: 640 }, 'dark', shot) // at this width the page has no sidebar
  const context = await browser.newContext({ viewport: { width: 1280, height: 640 }, deviceScaleFactor: 1 })
  const page = await context.newPage()
  await page.goto(pathToFileURL(join(HERE, 'social.html')).href + '?shot=' + encodeURIComponent(pathToFileURL(shot).href))
  await page.evaluate(() => document.fonts.ready)
  await page.waitForFunction(() => [...document.images].every((i) => i.complete && i.naturalWidth > 0))
  const out = join(OUT, 'social.png')
  await page.screenshot({ path: out })
  await context.close()
  execFileSync('magick', [out, '-strip', '-define', 'png:compression-level=9', out])
  report(out)
}

function report(file) {
  console.log(`${file.slice(OUT.length + 1).padEnd(20)} ${(statSync(file).size / 1024).toFixed(0).padStart(5)} KB`)
}
