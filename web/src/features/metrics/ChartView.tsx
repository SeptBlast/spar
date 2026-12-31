import type { Chart } from './useChart'
import { TimeSeriesChart } from './TimeSeriesChart'

/** ChartView shows one chart, or why there is none. */
export function ChartView({ title, data, error }: { title: string } & Chart) {
  const series = data?.series ?? []
  return (
    <div role="group" aria-label={`${title} chart`} className="grid min-w-0 gap-1">
      <h4 className="font-medium text-muted-foreground">{title}</h4>
      {error && <p className="text-status-warn">{error.message}</p>}
      {data ? (
        series.length > 0 ? (
          <TimeSeriesChart title={title} unit={data.unit} series={series} />
        ) : (
          <p className="text-muted-foreground">{data.note || 'No data'}</p>
        )
      ) : (
        !error && <p className="text-muted-foreground">Loading…</p>
      )}
      {data?.basis === 'containers' && series.length > 0 && (
        <p className="text-[11px] text-muted-foreground">
          Sum of the containers on this node (the node's own cgroup is not collected)
        </p>
      )}
      {data?.truncated && (
        <p className="text-status-warn">Truncated: only the first {series.length} series are shown.</p>
      )}
    </div>
  )
}
