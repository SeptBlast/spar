import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { boundTags, clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import { SparError } from '@/transport/transport'
import type { AISettings, Settings } from '@/transport/types'
import { SettingsDialog } from './SettingsDialog'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SETTINGS: Settings = {
  kubeconfigSources: [],
  defaultSources: [],
  cloudKubeconfigs: false,
  configPath: '~/.spar/config.yaml',
  cloudKubeconfigDir: '/home/u/.spar/kubeconfigs',
  clusters: { c2: boundTags(clusterInfo('c2', { name: 'prod' }), { production: true, readOnly: false }) },
  hotbar: [],
  informerGraceSeconds: 60,
  logBufferLines: 100_000,
  metricsPollSeconds: 30,
  ai: { providers: [], preview: 'first', redact: [] },
}

const WORK: AISettings = {
  providers: [{ name: 'Work', kind: 'openaicompat', baseURL: 'https://llm.test/v1', model: 'm1', keySaved: true }],
  preview: 'first',
  redact: [],
}

/** Renders Settings on the AI tab over a backend that keeps what is saved. */
async function open(ai: AISettings, handlers: MemoryHandlers = {}) {
  let stored: Settings = { ...SETTINGS, ai: structuredClone(ai) }
  const saved: Settings[] = []
  const keys: string[][] = []
  await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
    ListClusters: async () => [clusterInfo('c1', { name: 'dev' }), clusterInfo('c2', { name: 'prod' })],
    GetSettings: async () => structuredClone(stored),
    SaveSettings: async (s) => {
      saved.push(s)
      stored = structuredClone(s)
    },
    SetAIKey: async (name, key, origin) => {
      keys.push([name, key, origin])
      stored.ai!.providers.find((p) => p.name === name)!.keySaved = key !== ''
    },
    ...handlers,
  })
  const dialog = await screen.findByRole('dialog', { name: 'Settings' })
  await userEvent.click(await within(dialog).findByRole('tab', { name: 'AI' }))
  const ui = within(dialog)
  const click = (name: string, role = 'button') => userEvent.click(ui.getByRole(role, { name }))
  const field = (name: string) => ui.getByLabelText(name)
  return { ui, click, field, saved, keys }
}

describe('Settings AI tab', () => {
  it('presets fill the fields', async () => {
    const { ui, click, field } = await open(SETTINGS.ai!)
    expect(ui.getByText(/AI is off until a provider is added/)).toBeInTheDocument()
    await click('Add Claude')
    await click('Add OpenAI')
    await click('Add Ollama')
    await click('Add Ollama')
    expect(field('Claude kind')).toHaveValue('anthropic')
    expect(field('Claude model')).toHaveValue('claude-sonnet-5-5')
    expect(field('Claude local')).not.toBeChecked()
    expect(field('OpenAI kind')).toHaveValue('openaicompat')
    expect(field('OpenAI base URL')).toHaveValue('https://api.openai.com/v1')
    expect(field('OpenAI local')).not.toBeChecked()
    expect(field('Ollama base URL')).toHaveValue('http://localhost:11434/v1')
    expect(field('Ollama local')).toBeChecked()
    expect(field('Ollama 2 name')).toHaveValue('Ollama 2')
  })

  it('saves the edited settings, then the typed key', async () => {
    const { ui, click, field, saved, keys } = await open(SETTINGS.ai!)
    await click('Add Claude')
    await userEvent.clear(field('Claude name'))
    await userEvent.type(field('Provider 1 name'), 'Mine')
    expect(ui.getByTestId('Mine key status')).toHaveTextContent('Not set')
    await userEvent.type(field('Mine API key'), 'sk-typed')
    expect(field('Mine API key')).toHaveAttribute('type', 'password')
    await userEvent.type(field('Mine context window'), '5000')
    await userEvent.type(field('Mine input price'), '3')
    await userEvent.type(field('Mine output price'), '15')
    await userEvent.type(field('Mine model'), '-x')
    await userEvent.type(field('Mine base URL'), 'https://proxy.test')
    await userEvent.selectOptions(field('Default provider'), 'Mine')
    await userEvent.selectOptions(field('Preview before sending'), 'always')
    await userEvent.type(field('Redaction patterns'), 'corp-[[0-9]+{enter}{enter}x-1')
    await click('Log AI requests and replies', 'checkbox')
    await click('Save')
    await waitFor(() => expect(keys).toEqual([['Mine', 'sk-typed', 'https://proxy.test']]))
    expect(saved[0].ai).toEqual({
      providers: [
        {
          name: 'Mine',
          kind: 'anthropic',
          model: 'claude-sonnet-5-5-x',
          baseURL: 'https://proxy.test',
          contextWindow: 5000,
          priceInPerMTok: 3,
          priceOutPerMTok: 15,
        },
      ],
      default: 'Mine',
      preview: 'always',
      redact: ['corp-[0-9]+', 'x-1'],
      logContent: true,
    })
    expect(JSON.stringify(saved[0])).not.toContain('sk-typed')
  })

  it('shows Saved, never the key, and removes it', async () => {
    const { ui, click, field, keys } = await open(WORK)
    expect(ui.getByTestId('Work key status')).toHaveTextContent('Saved')
    expect(field('Work API key')).toHaveValue('')
    await click('Remove Work key')
    await waitFor(() => expect(ui.getByTestId('Work key status')).toHaveTextContent('Not set'))
    expect(keys).toEqual([['Work', '', 'https://llm.test']])
  })

  it('Test saves first and shows the status', async () => {
    let tool = true
    const { ui, click, field, saved, keys } = await open(WORK, {
      TestAIProvider: async (name) => ({ name, keySaved: true, toolUse: tool }),
    })
    await userEvent.type(field('Work API key'), 'sk-new')
    await userEvent.type(field('Work model'), '2')
    await click('Test Work')
    expect(await ui.findByRole('status')).toHaveTextContent('Connected; tool use works.')
    expect(saved[0].ai?.providers[0].model).toBe('m12')
    expect(keys).toEqual([['Work', 'sk-new', 'https://llm.test']])
    expect(field('Work API key')).toHaveValue('')
    tool = false
    await click('Test Work')
    await waitFor(() => expect(ui.getByRole('status')).toHaveTextContent('no tool use, so Ask is unavailable'))
  })

  it('Test shows the problem or the error', async () => {
    let fail = false
    const { ui, click } = await open(WORK, {
      TestAIProvider: async (name) => {
        if (fail) throw new SparError('invalid', 'no such provider')
        return { name, keySaved: true, toolUse: false, problem: 'Work: 401 Unauthorized' }
      },
    })
    await click('Test Work')
    expect(await ui.findByRole('status')).toHaveTextContent('Work: 401 Unauthorized')
    fail = true
    await click('Test Work')
    await waitFor(() => expect(ui.getByRole('status')).toHaveTextContent('no such provider'))
  })

  it('removes a provider and its default', async () => {
    const { click, saved } = await open({ ...WORK, default: 'Work' })
    await click('Remove Work')
    await click('Save')
    await waitFor(() => expect(saved[0]?.ai).toMatchObject({ providers: [], default: undefined }))
  })

  it('reports a key that could not be stored', async () => {
    const { ui, click, field } = await open(WORK, {
      SetAIKey: async () => {
        throw new SparError('internal', 'store the key: denied')
      },
    })
    await userEvent.type(field('Work API key'), 'sk')
    await click('Save')
    expect(await ui.findByRole('alert')).toHaveTextContent('Settings saved, but the API key was not: store the key: denied')
  })

  it('offers the three policies per cluster, off by default on production', async () => {
    const { click, field, saved } = await open(SETTINGS.ai!)
    await click('Clusters', 'tab')
    const dev = field('dev AI policy')
    expect(dev).toHaveValue('any')
    expect(field('prod AI policy')).toHaveValue('off')
    expect(within(dev).getAllByRole('option').map((o) => (o as HTMLOptionElement).value)).toEqual(['off', 'local-only', 'any'])
    await userEvent.selectOptions(dev, 'local-only')
    await click('Save')
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].clusters.c1.aiPolicy).toBe('local-only')
    expect(saved[0].clusters.c2.aiPolicy).toBeUndefined()
  })

  it('a typed key stays with its row through renames', async () => {
    const { ui, click, field, saved, keys } = await open(SETTINGS.ai!)
    await click('Add OpenAI')
    await userEvent.type(field('OpenAI API key'), 'sk-openai')
    await userEvent.selectOptions(field('Default provider'), 'OpenAI')
    await click('Add OpenAI')
    await userEvent.clear(field('OpenAI 2 base URL'))
    await userEvent.type(field('OpenAI 2 base URL'), 'https://proxy.test/v1')
    // Backspace through "OpenAI", the other row's name, and on.
    await userEvent.type(field('OpenAI 2 name'), '{backspace}{backspace}-proxy', {
      initialSelectionStart: 'OpenAI 2'.length,
    })
    expect(field('OpenAI-proxy base URL')).toHaveValue('https://proxy.test/v1')
    expect(ui.getByTestId('OpenAI-proxy key status')).toHaveTextContent('Not set')
    await click('Save')
    await waitFor(() => expect(keys).toEqual([['OpenAI', 'sk-openai', 'https://api.openai.com']]))
    expect(saved[0].ai?.default).toBe('OpenAI')
    expect(saved[0].ai?.providers.map((p) => p.name)).toEqual(['OpenAI', 'OpenAI-proxy'])
    expect(saved[0].ai?.providers[0]).not.toHaveProperty('row')
  })

  it('disables the key fields while Test or Save runs', async () => {
    let answer = () => {}
    const { field, click } = await open(WORK, {
      TestAIProvider: (name) =>
        new Promise((resolve) => {
          answer = () => resolve({ name, keySaved: true, toolUse: true })
        }),
    })
    await click('Test Work')
    expect(field('Work API key')).toBeDisabled()
    await act(async () => answer())
    await waitFor(() => expect(field('Work API key')).toBeEnabled())
  })

  it('disables the key fields while saving', async () => {
    const { field, click } = await open(WORK, { SaveSettings: () => new Promise(() => {}) })
    await click('Save')
    expect(field('Work API key')).toBeDisabled()
  })

  it('says the saved key goes when the URL moves', async () => {
    const { ui, field } = await open(WORK)
    const status = () => ui.getByTestId('Work key status')
    await userEvent.type(field('Work base URL'), '/x')
    expect(status()).toHaveTextContent('Saved')
    await userEvent.clear(field('Work base URL'))
    await userEvent.type(field('Work base URL'), 'https://other.test/v1')
    expect(status()).toHaveTextContent('Removed on Save: the URL changed')
  })

  it('keeps the context window a whole number', async () => {
    const { field } = await open(WORK)
    await userEvent.type(field('Work context window'), '8.5e-1')
    expect(field('Work context window')).toHaveValue('851')
  })

  it('stores no policy when any is chosen outside production', async () => {
    const { click, field, saved } = await open(SETTINGS.ai!)
    await click('Clusters', 'tab')
    await userEvent.selectOptions(field('dev AI policy'), 'off')
    await userEvent.selectOptions(field('dev AI policy'), 'any')
    await userEvent.selectOptions(field('prod AI policy'), 'any')
    await click('Save')
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].clusters.c1.aiPolicy).toBeUndefined()
    expect(saved[0].clusters.c2.aiPolicy).toBe('any')
  })

  it('says nothing when a Test is not confirmed', async () => {
    const { ui, click } = await open(WORK, {
      SaveSettings: async () => {
        throw new SparError('forbidden', 'cancelled by user')
      },
    })
    await click('Test Work')
    await waitFor(() => expect(ui.getByRole('button', { name: 'Test Work' })).toBeEnabled())
    expect(ui.queryByRole('status')).toBeNull()
  })
})

describe('Settings AI save races', () => {
  it('disables Save while Test runs, also after a tab switch', async () => {
    const { ui, click } = await open(WORK, { TestAIProvider: () => new Promise(() => {}) })
    await click('Test Work')
    expect(ui.getByRole('button', { name: 'Save' })).toBeDisabled()
    await click('General', 'tab')
    await click('AI', 'tab')
    expect(ui.getByRole('button', { name: 'Test Work' })).toBeDisabled()
  })

  it('shows what the backend has when the key of a moved URL is not stored', async () => {
    let stored: Settings = { ...SETTINGS, ai: structuredClone(WORK) }
    const { ui, click, field } = await open(WORK, {
      GetSettings: async () => structuredClone(stored),
      SaveSettings: async (s) => {
        stored = structuredClone(s)
        // The backend drops the key of a moved origin.
        stored.ai!.providers[0].keySaved = false
      },
      SetAIKey: async () => {
        throw new SparError('internal', 'store the key: denied')
      },
    })
    await userEvent.clear(field('Work base URL'))
    await userEvent.type(field('Work base URL'), 'https://other.test/v1')
    await userEvent.type(field('Work API key'), 'sk')
    await click('Save')
    await ui.findByRole('alert')
    await userEvent.clear(field('Work API key'))
    expect(ui.getByTestId('Work key status')).toHaveTextContent('Not set')
  })
})
