import { useState, type FormEvent } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { errorText } from '@/features/actions/actionText'
import { useEditorTheme } from '@/features/editor/theme'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { Editor } from '@/lib/monaco'
import type { HelmChartRef, HelmRepoSpec } from '@/transport/types'
import { useHelm } from './helmStore'
import { useHelmCall } from './useHelmCall'

const EMPTY_REPO: HelmRepoSpec = {
  name: '',
  url: '',
  username: '',
  password: '',
  caFile: '',
}

/**
 * Helm ▸ Charts: repositories, search over their cached indexes, and one
 * chart's README, versions and default values with Install. No repository or
 * registry is contacted until Add, Update or a chart is opened.
 */
export default function ChartsView({ paneId }: { paneId: string }) {
  const transport = useTransport()
  const [refresh, setRefresh] = useState(0)
  const [query, setQuery] = useState('')
  const [chart, setChart] = useState<HelmChartRef | null>(null)
  const [oci, setOci] = useState('')
  const [form, setForm] = useState<HelmRepoSpec>(EMPTY_REPO)
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const repos = useHelmCall(() => transport.call('HelmRepos'), [refresh])
  const charts = useHelmCall(() => transport.call('HelmSearchCharts', query), [query, refresh])

  const act = async (label: string, call: () => Promise<void>) => {
    setBusy(label)
    setError(null)
    try {
      await call()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(null)
      setRefresh((n) => n + 1)
    }
  }
  const add = (e: FormEvent) => {
    e.preventDefault()
    void act('Adding repository…', async () => {
      await transport.call('HelmAddRepo', form)
      setForm(EMPTY_REPO)
    })
  }
  const field = (key: 'name' | 'url' | 'username' | 'password' | 'caFile', label: string, type = 'text') => (
    <Input
      aria-label={label}
      placeholder={label}
      type={type}
      autoComplete="off"
      className="h-7 text-xs"
      value={form[key]}
      onChange={(e) => setForm((f) => ({ ...f, [key]: e.target.value }))}
    />
  )

  return (
    <div className="flex min-h-0 flex-1">
      <div className="flex w-1/2 min-w-0 flex-col gap-3 overflow-y-auto border-r p-3 text-xs">
        <section aria-label="Repositories" className="grid gap-1">
          <div className="flex items-center gap-2">
            <h3 className="font-semibold">Repositories</h3>
            <Button
              variant="outline"
              size="xs"
              className="ml-auto"
              disabled={!!busy || !repos.data?.length}
              onClick={() => void act('Updating repositories…', () => transport.call('HelmUpdateRepos', []))}
            >
              Update all
            </Button>
          </div>
          <ul className="grid gap-0.5">
            {(repos.data ?? []).map((r) => (
              <li key={r.name} className="flex items-center gap-2">
                <span className="font-medium">{r.name}</span>
                <span className="truncate text-muted-foreground" title={r.url}>
                  {r.url}
                </span>
                <span className="ml-auto flex gap-1">
                  <Button
                    variant="outline"
                    size="xs"
                    aria-label={`Update ${r.name}`}
                    disabled={!!busy}
                    onClick={() => void act(`Updating ${r.name}…`, () => transport.call('HelmUpdateRepos', [r.name]))}
                  >
                    Update
                  </Button>
                  <Button
                    variant="outline"
                    size="xs"
                    aria-label={`Remove ${r.name}`}
                    disabled={!!busy}
                    onClick={() => void act(`Removing ${r.name}…`, () => transport.call('HelmRemoveRepo', r.name))}
                  >
                    Remove
                  </Button>
                </span>
              </li>
            ))}
          </ul>
          <form onSubmit={add} aria-label="Add repository" className="grid grid-cols-2 gap-1">
            {field('name', 'Repository name')}
            {field('url', 'Repository URL (https://…)')}
            {field('username', 'Username (optional)')}
            {field('password', 'Password (optional)', 'password')}
            {field('caFile', 'CA file (optional)')}
            <Button type="submit" size="xs" disabled={!!busy || !form.name || !form.url}>
              Add repository
            </Button>
          </form>
        </section>
        {busy && <p role="status">{busy}</p>}
        {(error ?? repos.error ?? charts.error) && (
          <p role="alert" className="break-words text-status-error">
            {error ?? repos.error ?? charts.error}
          </p>
        )}
        <form
          aria-label="Open an OCI chart"
          className="flex gap-1"
          onSubmit={(e) => {
            e.preventDefault()
            setChart({ chart: oci.trim(), version: '' })
          }}
        >
          <Input
            aria-label="OCI chart reference"
            placeholder="oci://registry/path/chart"
            className="h-7 text-xs"
            value={oci}
            onChange={(e) => setOci(e.target.value)}
          />
          <Button type="submit" variant="outline" size="xs" disabled={!oci.trim().startsWith('oci://')}>
            Open
          </Button>
        </form>
        <Input
          type="search"
          aria-label="Search charts"
          placeholder="Search charts"
          className="h-7 shrink-0 text-xs"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <ul aria-label="Charts" className="grid gap-0.5">
          {(charts.data ?? []).map((c) => (
            <li key={`${c.repo}/${c.name}`}>
              <button
                type="button"
                className="grid w-full rounded px-1 py-0.5 text-left hover:bg-accent"
                onClick={() => setChart({ chart: `${c.repo}/${c.name}`, version: '' })}
              >
                <span className="font-medium">
                  {c.repo}/{c.name} <span className="font-normal text-muted-foreground">{c.version}</span>
                </span>
                <span className="truncate text-muted-foreground">{c.description}</span>
              </button>
            </li>
          ))}
        </ul>
        {!charts.loading && !charts.data?.length && (
          <p className="text-muted-foreground">No charts. Add a repository, or update it.</p>
        )}
      </div>
      <div className="flex min-w-0 flex-1 flex-col">
        {chart ? (
          <Chart key={chart.chart} paneId={paneId} initial={chart} />
        ) : (
          <p className="p-6 text-center text-sm text-muted-foreground">Choose a chart to see its README and values.</p>
        )}
      </div>
    </div>
  )
}

function Chart({ paneId, initial }: { paneId: string; initial: HelmChartRef }) {
  const transport = useTransport()
  const theme = useEditorTheme()
  const cluster = usePaneCluster(paneId)
  const open = useHelm((s) => s.open)
  const [version, setVersion] = useState(initial.version)
  const info = useHelmCall(
    () => transport.call('HelmChartInfo', { chart: initial.chart, version }),
    [initial.chart, version],
  )
  const d = info.data
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto p-3 text-xs">
      <div className="flex items-center gap-2">
        <h3 className="truncate font-semibold">{initial.chart}</h3>
        {d && (
          <select
            aria-label="Chart version"
            className="h-7 rounded-md border border-input bg-transparent px-1"
            value={d.version}
            onChange={(e) => setVersion(e.target.value)}
          >
            {(d.versions?.length ? d.versions : [d.version]).map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </select>
        )}
        <Button
          size="xs"
          className="ml-auto"
          disabled={!d || info.loading}
          onClick={() =>
            d && open({ kind: 'install', cluster: cluster ?? '', chart: initial.chart, version: d.version, values: d.values })
          }
        >
          Install…
        </Button>
      </div>
      {info.loading && <p role="status">Fetching chart…</p>}
      {info.error && (
        <p role="alert" className="text-status-error">
          {info.error}
        </p>
      )}
      {d && (
        <>
          <p className="text-muted-foreground">
            {d.description}
            {d.appVersion && ` · app ${d.appVersion}`}
          </p>
          <pre className="rounded border p-2 font-mono whitespace-pre-wrap">{d.readme || 'No README.'}</pre>
          <h4 className="font-semibold">Default values</h4>
          <div role="group" aria-label="Default values" className="h-72 shrink-0 overflow-hidden rounded border">
            <Editor
              value={d.values}
              language="yaml"
              theme={theme}
              options={{ readOnly: true, automaticLayout: true, minimap: { enabled: false }, fontSize: 12 }}
            />
          </div>
        </>
      )}
    </div>
  )
}
