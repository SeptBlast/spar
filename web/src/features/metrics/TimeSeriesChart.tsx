import { useEffect, useMemo, useRef, useSyncExternalStore } from 'react'
import uPlot from 'uplot'
import 'uplot/dist/uPlot.min.css'
import type { MetricsLine } from '@/transport/types'
import { formatValue, isolatedPoints, seriesName, toAligned } from './series'

const HEIGHT = 120
const COLORS = 6
/** Byte axes step in powers of two, so the labels are whole IEC values. */
const BINARY_STEPS = Array.from({ length: 51 }, (_, i) => 2 ** i)

function subscribeTheme(changed: () => void) {
  const observer = new MutationObserver(changed)
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] })
  return () => observer.disconnect()
}
const isDark = () => document.documentElement.classList.contains('dark')

/**
 * TimeSeriesChart draws series on a shared step grid. A missing sample is a gap
 * in the line, never a zero. Colours are the theme's CSS variables.
 */
export function TimeSeriesChart({ title, unit, series }: { title: string; unit: string; series: MetricsLine[] }) {
  const host = useRef<HTMLDivElement>(null)
  const plot = useRef<uPlot | null>(null)
  // A canvas keeps the colours it was drawn with: a theme change redraws.
  const dark = useSyncExternalStore(subscribeTheme, isDark)
  const data = useMemo(() => toAligned(series), [series])
  const names = JSON.stringify(series.map((s) => seriesName(s.labels, title)))

  // Before the effect that creates the chart, which reads it.
  const latest = useRef(data)
  useEffect(() => {
    latest.current = data
    plot.current?.setData(data)
  }, [data])

  useEffect(() => {
    const el = host.current
    if (!el) return
    const css = getComputedStyle(document.documentElement)
    const color = (name: string) => css.getPropertyValue(name).trim()
    const axis: uPlot.Axis = {
      stroke: color('--muted-foreground'),
      grid: { stroke: color('--border'), width: 1 },
      ticks: { stroke: color('--border'), width: 1 },
    }
    const value = (v: number) => formatValue(unit, v)
    const chart = new uPlot(
      {
        width: el.clientWidth || 300,
        height: HEIGHT,
        scales: { y: { range: (_u, _min, max) => [0, max > 0 ? max * 1.1 : 1] } },
        axes: [
          axis,
          {
            ...axis,
            size: 64,
            incrs: unit.startsWith('bytes') ? BINARY_STEPS : undefined,
            values: (_u, ticks) => ticks.map(value),
          },
        ],
        series: [
          {},
          ...(JSON.parse(names) as string[]).map((label, i) => ({
            label,
            stroke: color(`--chart-${(i % COLORS) + 1}`),
            width: 1.5,
            spanGaps: false,
            points: { filter: (u: uPlot, seriesIdx: number) => isolatedPoints(u.data[seriesIdx]) },
            value: (_u: uPlot, v: number | null) => (v == null ? '—' : value(v)),
          })),
        ],
      },
      latest.current,
      el,
    )
    plot.current = chart
    const resize = new ResizeObserver(() => {
      if (el.clientWidth) chart.setSize({ width: el.clientWidth, height: HEIGHT })
    })
    resize.observe(el)
    return () => {
      resize.disconnect()
      plot.current = null
      chart.destroy()
    }
  }, [names, unit, dark])

  return <div ref={host} className="min-w-0 text-[11px]" />
}
