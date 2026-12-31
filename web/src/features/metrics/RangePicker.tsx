import { RefreshCw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { useCharts, type ChartKind, type ChartRange } from './chartStore'

const RANGES: ChartRange[] = ['1h', '6h', '24h', '7d']

/** RangePicker chooses the time range of a detail type's charts and refreshes them. */
export function RangePicker({ kind }: { kind: ChartKind }) {
  const range = useCharts((s) => s.range[kind])
  return (
    <div role="group" aria-label="Chart range" className="flex items-center gap-0.5">
      {RANGES.map((r) => (
        <Button
          key={r}
          size="xs"
          variant={r === range ? 'secondary' : 'ghost'}
          aria-pressed={r === range}
          onClick={() => useCharts.getState().setRange(kind, r)}
        >
          {r}
        </Button>
      ))}
      <Button
        size="icon-xs"
        variant="ghost"
        className="ml-auto"
        aria-label="Refresh charts"
        title="Refresh charts"
        onClick={() => useCharts.getState().refresh(kind)}
      >
        <RefreshCw aria-hidden />
      </Button>
    </div>
  )
}
