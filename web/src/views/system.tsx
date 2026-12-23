// System: is the machine itself healthy, is it still what the repo says, and
// can Vesper see everything it needs to? A part the host does not have (a
// sensor, a heartbeat, a repo to compare with) is left out, not shown empty.
import { Fragment } from 'preact'
import { useEffect } from 'preact/hooks'
import type { ViewProps } from '../app'
import type { Snapshot } from '../types'
import { ago, bytes, dateTime, humanize, mem as memSize, pct, plural, precise, sourceName } from '../format'
import { parts, tempLevel } from '../derive'
import type { FigProps } from '../components/ui'
import { Empty, Figures, Glyph, Meter, PageHead, Section, Spark, State } from '../components/ui'
import { IconChevron } from '../components/icons'

export function throttleWords(hex?: string): string | null {
  if (!hex) return null
  const v = parseInt(hex.replace(/^0x/, ''), 16)
  if (!v) return 'No under-voltage or throttling this boot'
  const now: string[] = []
  const before: string[] = []
  if (v & 0x1) now.push('under-voltage')
  if (v & 0x2) now.push('the ARM frequency capped')
  if (v & 0x4) now.push('throttling')
  if (v & 0x8) now.push('the soft temperature limit')
  if (v & 0x10000) before.push('under-voltage')
  if (v & 0x40000) before.push('throttling')
  if (v & 0x80000) before.push('the soft temperature limit')
  if (now.length) return `Right now: ${now.join(', ')}`
  if (before.length) return `Earlier this boot: ${before.join(', ')}`
  return `Flags ${hex}`
}

/** The collector's "1 problem(s) found" in plain words: "1 problem found", "2 problems found". */
export function plainCount(text: string): string {
  return text.replace(/\b(\d+) (\w+)\(s\)/g, (_, n: string, w: string) => `${n} ${w}${n === '1' ? '' : 's'}`)
}

export function SystemView({ snap, now, route }: ViewProps) {
  useEffect(() => {
    if (route[1]) document.getElementById('sys-' + route[1])?.scrollIntoView({ block: 'start' })
  }, [route[1]])
  const h = snap.host
  const mem = h.mem_total ? 100 - pct(h.mem_available, h.mem_total) : 0
  const swap = h.swap_total ? 100 - pct(h.swap_free, h.swap_total) : 0
  const hist = h.history ?? []
  const thr = throttleWords(h.throttled)
  const jobsBad = snap.timers.filter((t) => t.highlight && (t.level === 'warn' || t.level === 'crit')).length
  const has = parts(snap)
  const disk = h.disks[0]
  // a drive that states its limit gets a row and a bar; the rest share one line
  const drives = h.sensors ?? []
  const unjudged = drives.filter((x) => x.limit_c == null)
  const limit = h.temp_limit_c
  const tempCaption = h.temp_c == null ? 'no sensor on this host'
    : thr && h.throttled !== '0x0' ? thr
      : [limit != null ? `limit ${Math.round(limit)} °C` : 'CPU', h.throttled === '0x0' ? 'not throttled' : ''].filter(Boolean).join(' · ')
  // the fourth figure is the write rate where a device is named for it, and
  // the first disk everywhere else
  const fourth: FigProps = h.write_device || h.writes_gib_day != null
    ? { label: 'Writes', value: h.writes_gib_day != null ? h.writes_gib_day.toFixed(1) : '—', unit: h.writes_gib_day != null ? 'GiB/day' : undefined, caption: h.write_device ? `to ${h.write_device}` : 'to the boot disk' }
    : disk ? { label: `Disk ${disk.mount}`, value: Math.round(pct(disk.used, disk.size)), unit: '%', caption: `${bytes(disk.used)} of ${bytes(disk.size)}`, level: pct(disk.used, disk.size) >= 90 ? 'warn' : undefined }
      : { label: 'Swap', value: Math.round(swap), unit: '%', caption: h.swap_total ? `${memSize(h.swap_total - h.swap_free)} of ${memSize(h.swap_total)}` : 'none configured' }
  return (
    <div>
      <PageHead title="System" sub={<>{h.name}{h.os ? ` · ${h.os}` : ''}{h.kernel ? ` · kernel ${h.kernel}` : ''} · up {precise(h.uptime_s * 1000)}</>} />
      <Figures items={[
        { label: 'Temperature', value: h.temp_c != null ? Math.round(h.temp_c) : '—', unit: h.temp_c != null ? '°C' : undefined, caption: tempCaption, level: h.temp_c != null ? tempLevel(h.temp_c, limit) : undefined },
        { label: 'CPU', value: h.cpu_pct != null ? Math.round(h.cpu_pct) : '—', unit: '%', caption: `${plural(h.cpus, 'thread')} · load ${h.load.map((x) => x.toFixed(2)).join(' ')}` },
        { label: 'Memory', value: Math.round(mem), unit: '%', caption: `${memSize(h.mem_total - h.mem_available)} of ${memSize(h.mem_total)}`, level: mem > 90 ? 'warn' : undefined },
        fourth,
      ]} />

      <Section title="Last 30 minutes" id="sys-host">
        <div class="panel" style={{ display: 'grid', gap: '22px' }}>
          <div>
            <div class="chart-head"><span>CPU</span><b>{h.cpu_pct != null ? `${Math.round(h.cpu_pct)}%` : '—'}</b></div>
            <Spark values={hist.map((x) => x.cpu)} w={720} h={64} fluid grid />
          </div>
          <div>
            <div class="chart-head"><span>Memory used</span><b>{Math.round(mem)}%</b></div>
            <Spark values={hist.map((x) => x.mem)} w={720} h={64} fluid grid />
            <div class="chart-lbl"><span>30 min ago</span><span>now</span></div>
          </div>
        </div>
      </Section>

      <Section title="Machine">
        <dl class="kv">
          {h.disks.map((d) => (
            <Fragment key={d.mount}><dt>Disk {d.mount}</dt><dd>{bytes(d.used)} of {bytes(d.size)} <span class="muted">({Math.round(pct(d.used, d.size))}%{d.fs ? ` · ${d.fs}` : ''})</span><Meter pct={pct(d.used, d.size)} level={pct(d.used, d.size) >= 90 ? 'warn' : 'plain'} label={`Disk ${d.mount}`} /></dd></Fragment>
          ))}
          {h.swap_total > 0 && <><dt>Swap</dt><dd>{memSize(h.swap_total - h.swap_free)} of {memSize(h.swap_total)} <span class="muted">({Math.round(swap)}%)</span></dd></>}
          {h.temp_c != null && <><dt>CPU temperature</dt><dd>{h.temp_c.toFixed(1)} °C <span class="muted">({[limit != null ? `limit ${Math.round(limit)} °C` : 'no limit stated, so it is shown and not judged', h.temp_sensor ? `sensor ${h.temp_sensor}` : ''].filter(Boolean).join(' · ')})</span></dd></>}
          {drives.filter((x) => x.limit_c != null).map((x) => (
            <Fragment key={x.name}><dt>Drive {x.name}</dt><dd>{x.c.toFixed(1)} °C <span class="muted">(limit {Math.round(x.limit_c!)} °C)</span><Meter pct={pct(x.c, x.limit_c!)} level={tempLevel(x.c, x.limit_c) ?? 'plain'} label={`Drive ${x.name} against its limit`} /></dd></Fragment>
          ))}
          {unjudged.length > 0 && <><dt>{unjudged.length === drives.length ? 'Drives' : 'Other drives'}</dt><dd>{unjudged.map((x) => `${x.name} ${Math.round(x.c)} °C`).join(' · ')}</dd></>}
          {thr && <><dt>Power and heat</dt><dd>{thr}</dd></>}
          {h.os && <><dt>Operating system</dt><dd>{h.os}</dd></>}
          {h.kernel && <><dt>Kernel</dt><dd><code>{h.kernel}</code></dd></>}
          {snap.maintenance && <><dt>Maintenance mode</dt><dd>on since {dateTime(snap.maintenance.since)}</dd></>}
        </dl>
      </Section>

      <Section title="Checks" id="sys-checks">
        <div class="rows">
          {has.heartbeat && (
            <div class="row" style={{ gridTemplateColumns: '16px minmax(0,1fr) auto' }}>
              <Glyph level={snap.heartbeat.level === 'info' ? 'ok' : snap.heartbeat.level} size={14} />
              <span class="main-col">
                <span class="ttl"><span>Heartbeat to the dead-man switch</span></span>
                <span class="sub wrap">{snap.heartbeat.level === 'unknown' && !snap.heartbeat.last ? 'No ping seen in the journal yet.'
                  : snap.heartbeat.ok ? `${snap.heartbeat.pings_24h} of ${snap.heartbeat.runs_24h} pings in 24 hours, the last ${ago(snap.heartbeat.last, now)}.`
                    : `Withheld: ${snap.heartbeat.reason ?? 'no reason given'}.`}</span>
              </span>
              <span />
            </div>
          )}
          {has.health && (
            <div class="row" style={{ gridTemplateColumns: '16px minmax(0,1fr) auto' }}>
              <Glyph level={snap.health.level} size={14} />
              <span class="main-col">
                <span class="ttl"><span>Daily health check</span></span>
                <span class="sub wrap">{snap.health.last ? `Ran ${ago(snap.health.last, now)}${snap.health.result ? `: ${plainCount(snap.health.result).replace(/\.$/, '')}` : ''}.` : 'No run in the journal yet.'}</span>
              </span>
              <span />
            </div>
          )}
          <a class="row" href="#/jobs" style={{ gridTemplateColumns: '16px minmax(0,1fr) auto' }}>
            <Glyph level={jobsBad ? 'warn' : 'ok'} size={14} />
            <span class="main-col">
              <span class="ttl"><span>Scheduled jobs</span></span>
              <span class="sub">{jobsBad ? `${plural(jobsBad, 'homelab job')} failed or disabled` : `${plural(snap.timers.filter((t) => t.highlight).length, 'homelab job')}, every last run fine`}</span>
            </span>
            <IconChevron size={14} />
          </a>
        </div>
        {snap.health.categories.length > 0 && (
          <ul class="cats" aria-label="Health check categories">
            {snap.health.categories.map((c) => (
              <li key={c.name} class={c.open ? 'open' : ''}><Glyph level={c.open ? 'warn' : 'ok'} size={12} />{humanize(c.name)}{c.open && c.since ? <small> since {dateTime(c.since)}</small> : null}</li>
            ))}
          </ul>
        )}
      </Section>

      {has.drift && (
        <Section title="Config drift" id="sys-drift">
          <Drift snap={snap} now={now} />
        </Section>
      )}

      <Section title="What Vesper can see" id="sys-sources" aside={`${snap.sources.filter((s) => s.ok).length} of ${snap.sources.length} sources`}>
        <div class="rows">
          {snap.sources.map((s) => (
            <div key={s.name} class="row" style={{ gridTemplateColumns: '16px minmax(0,1fr) auto' }}>
              <Glyph level={s.ok ? 'ok' : 'unknown'} size={14} />
              <span class="main-col">
                <span class="ttl"><span>{sourceName(s.name)}</span></span>
                <span class={`sub${s.ok ? '' : ' wrap'}`}>{s.ok ? `read in ${s.duration_ms.toFixed(0)} ms` : <code style={{ color: 'var(--down-ink)' }}>{s.error}</code>}</span>
              </span>
              <span class="end">{s.ok ? ago(s.at, now) : 'failed'}</span>
            </div>
          ))}
        </div>
        <p class="sec-note">If a source cannot be read, Vesper says so instead of showing an all-clear.</p>
      </Section>
    </div>
  )
}

function Drift({ snap, now }: { snap: Snapshot; now: number }) {
  const d = snap.drift
  if (d.result !== 'clean' && d.result !== 'drift') return <div class="panel"><State level="unknown">Can't be checked</State> <span class="muted">{d.error ?? 'The MANIFEST could not be read.'}</span></div>
  return (
    <div class="panel">
      <p class="drift-head">
        {d.result === 'clean' ? <span class="strong">All {d.tracked} tracked files match the repo.</span> : <State level="warn">{plural(d.files.length + d.disabled_timers.length, 'difference')} from the repo</State>}
        <span class="muted">Checked {ago(d.checked, now)}.{d.uncommitted ? ` ${plural(d.uncommitted, 'uncommitted change')} in the repo.` : ''}</span>
      </p>
      {(d.files.length > 0 || d.disabled_timers.length > 0) ? (
        <ul class="drift-files" style={{ marginTop: '10px', borderTop: '1px solid var(--line)' }}>
          {d.files.map((f) => <li key={f.path}><code>{f.path}</code><span>{f.state}{f.note ? `, ${f.note}` : ''}</span></li>)}
          {d.disabled_timers.map((t) => <li key={t}><code>{t}</code><span>disabled, but the MANIFEST says enabled</span></li>)}
        </ul>
      ) : d.result === 'clean' ? null : <Empty left>No file details.</Empty>}
    </div>
  )
}
