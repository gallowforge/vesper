// A host that has only what every Linux machine has: services and the kernel's
// own figures. No backup tool, notifier, repo, heartbeat, health check or
// temperature sensor. Nothing about a part it lacks may reach the page.
import { render } from 'preact'
import { act } from 'preact/test-utils'
import { afterEach, describe, expect, it } from 'vitest'
import { normalizeSnap, parts, tempLevel } from '../derive'
import { paletteItems } from '../components/palette'
import type { Snapshot } from '../types'
import { SystemView } from './system'
import { BackupsView } from './backups'
import { HistoryView } from './history'

const NOW = Date.parse('2026-03-10T07:42:00Z')
const GiB = 2 ** 30

const bare = (): Snapshot => normalizeSnap({
  schema: 2, generated: '2026-03-10T07:41:58Z', title: 'homelab',
  status: { level: 'ok', headline: 'Nothing needs you.', attention: [], blind: [] },
  host: { name: 'homelab', os: 'Debian GNU/Linux 13 (trixie)', kernel: '6.12.48+deb13-amd64', cpus: 16, uptime_s: 86400, load: [0.4, 0.3, 0.2], cpu_pct: 3,
    mem_total: 32 * GiB, mem_available: 24 * GiB, swap_total: 0, swap_free: 0, disks: [{ mount: '/', fs: 'btrfs', size: 1000 * GiB, used: 200 * GiB }], level: 'ok' },
  services: [{ id: 'ssh', title: 'ssh', kind: 'unit', state: 'up', level: 'ok', detail: 'running', beats: 'u' }],
  backups: { level: 'off', off: true, bytes: 0, sets: [], runs: [] },
  drill: { level: 'off', runs: [] },
  alerts: { level: 'off', off: true, open: [], incidents: [], sent_24h: 0, sent_7d: 0 },
  timers: [], drift: { level: 'off', result: 'off', tracked: 0, files: [], uncommitted: 0, disabled_timers: [] },
  heartbeat: { level: 'off', ok: false, pings_24h: 0, runs_24h: 0 }, health: { level: 'off', categories: [] }, runbooks: [],
  sources: [{ name: 'host', ok: true, at: '2026-03-10T07:41:58Z', duration_ms: 1 }],
} as unknown as Snapshot)

function show(node: preact.ComponentChild): string {
  const root = document.createElement('div')
  document.body.append(root)
  act(() => render(node, root))
  return root.textContent ?? ''
}

afterEach(() => {
  document.body.innerHTML = ''
})

describe('a host with none of the optional parts', () => {
  it('knows which parts it has', () => {
    expect(parts(bare())).toEqual({ backups: false, alerts: false, drift: false, heartbeat: false, health: false })
    const s = bare()
    s.drill.level = 'ok'
    expect(parts(s).backups).toBe(true)
  })

  it('shows the machine and leaves out every part it lacks', () => {
    const text = show(<SystemView snap={bare()} now={NOW} route={['system']} />)
    expect(text).toContain('16 threads')
    expect(text).toContain('no sensor on this host')
    expect(text).toContain('8.0 GiB of 32.0 GiB')
    expect(text).toContain('215 GB of 1.1 TB')
    expect(text).toContain('btrfs')
    for (const absent of ['Config drift', 'Heartbeat', 'Daily health check', 'Not set up', 'Writes', 'boot disk', 'throttl', '85 °C', 'MANIFEST']) {
      expect(text, absent).not.toContain(absent)
    }
  })

  it('has no Backups place to jump to, and says why at its address', () => {
    expect(paletteItems(bare()).map((i) => i.title)).not.toContain('Backups')
    const text = show(<BackupsView snap={bare()} now={NOW} route={['backups']} />)
    expect(text).toContain('No backup source is set up on this host.')
    expect(text).not.toContain('Restore drill')
  })

  it('keeps History to what can happen there', () => {
    const text = show(<HistoryView snap={bare()} now={NOW} route={['history']} />)
    expect(text).toContain('Failed jobs, newest first.')
    for (const absent of ['Pushes', 'Alerts per day', 'Open now', 'Backups']) expect(text, absent).not.toContain(absent)
  })
})

describe('temperatures', () => {
  it('are judged against the limit stated for that sensor, or not at all', () => {
    expect(tempLevel(86, undefined)).toBeUndefined()
    expect(tempLevel(86, 100)).toBeUndefined()
    expect(tempLevel(95, 100)).toBe('warn')
    expect(tempLevel(100, 100)).toBe('crit')
    expect(tempLevel(80, 85)).toBe('warn')
    expect(tempLevel(79.9, 85)).toBeUndefined()
  })

  it('show the CPU against its limit and each drive against its own', () => {
    const s = bare()
    Object.assign(s.host, { temp_c: 47.2, temp_limit_c: 95, temp_sensor: 'k10temp', sensors: [{ name: 'nvme0', c: 41.9, limit_c: 84.8 }, { name: 'sda', c: 33 }] })
    const text = show(<SystemView snap={s} now={NOW} route={['system']} />)
    expect(text).toContain('limit 95 °C')
    expect(text).toContain('sensor k10temp')
    expect(text).toContain('Drive nvme0')
    expect(text).toContain('41.9 °C (limit 85 °C)')
    expect(text).toContain('Other drivessda 33 °C')
  })

  it('still read a Raspberry Pi: its flags in words, its writes to the named device', () => {
    const s = bare()
    Object.assign(s.host, { temp_c: 81.2, temp_limit_c: 85, throttled: '0x50000', write_device: 'sda', writes_gib_day: 2.4 })
    const text = show(<SystemView snap={s} now={NOW} route={['system']} />)
    expect(text).toContain('Earlier this boot: under-voltage, throttling')
    expect(text).toContain('to sda')
    expect(text).toContain('2.4')
  })
})
