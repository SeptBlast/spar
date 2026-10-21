import type { ReactNode } from 'react'
import { LinkCell } from '@/features/resources/cells/LinkCell'
import { list, record, str, type Obj } from '../fields'
import { Collapsible } from './Collapsible'
import { itemPaths, projectedSource, volumeType } from './podFormat'
import { Prop, PropertiesTable } from './PropertiesTable'

/** Display names of volume sources, in display order (spec §6.6). */
const GROUPS: [string, string][] = [
  ['emptyDir', 'EmptyDir'],
  ['configMap', 'ConfigMap'],
  ['secret', 'Secret'],
  ['projected', 'Projected'],
  ['downwardAPI', 'DownwardAPI'],
  ['persistentVolumeClaim', 'PersistentVolumeClaim'],
  ['hostPath', 'HostPath'],
  ['csi', 'CSI'],
  ['ephemeral', 'Ephemeral'],
  ['nfs', 'NFS'],
  ['image', 'Image'],
]

function groupLabel(type: string): string {
  return GROUPS.find(([k]) => k === type)?.[1] ?? type.charAt(0).toUpperCase() + type.slice(1)
}

function groupRank(type: string): number {
  const i = GROUPS.findIndex(([k]) => k === type)
  return i < 0 ? GROUPS.length : i
}

/** Opens a referenced object (ConfigMap, Secret, PVC) in the pane; absent when it cannot. */
export type OpenRef = (kind: string, name: string) => (() => void) | undefined

function VolumeDetails({ v, type, openRef }: { v: Obj; type: string; openRef: OpenRef }) {
  const src = record(v[type])
  const rows: ReactNode[] = []
  switch (type) {
    case 'emptyDir':
      rows.push(
        <Prop key="medium" label="Medium">
          {str(src.medium) || 'node disk'}
        </Prop>,
        <Prop key="size" label="Size limit">
          {str(src.sizeLimit)}
        </Prop>,
      )
      break
    case 'configMap':
    case 'secret': {
      const kind = type === 'configMap' ? 'ConfigMap' : 'Secret'
      const name = str(type === 'configMap' ? src.name : src.secretName)
      rows.push(
        <Prop key="name" label={kind}>
          <LinkCell text={name} onOpen={openRef(kind, name)} />
        </Prop>,
        <Prop key="items" label="Items">
          {itemPaths(src.items)}
        </Prop>,
        <Prop key="optional" label="Optional">
          {src.optional === true ? 'yes' : ''}
        </Prop>,
      )
      break
    }
    case 'projected':
      rows.push(
        <Prop key="sources" label="Sources">
          <ul className="grid gap-0.5">
            {list(src.sources).map((s, i) => (
              <li key={i}>{projectedSource(s)}</li>
            ))}
          </ul>
        </Prop>,
      )
      break
    case 'downwardAPI':
      rows.push(
        <Prop key="items" label="Items">
          {itemPaths(src.items)}
        </Prop>,
      )
      break
    case 'persistentVolumeClaim': {
      const claim = str(src.claimName)
      rows.push(
        <Prop key="claim" label="Claim">
          <LinkCell text={claim} onOpen={openRef('PersistentVolumeClaim', claim)} />
        </Prop>,
        <Prop key="ro" label="Read only">
          {src.readOnly === true ? 'yes' : ''}
        </Prop>,
      )
      break
    }
    case 'hostPath':
      rows.push(
        <Prop key="path" label="Path">
          {str(src.path)}
        </Prop>,
        <Prop key="type" label="Type">
          {str(src.type)}
        </Prop>,
      )
      break
    case 'csi':
      rows.push(
        <Prop key="driver" label="Driver">
          {str(src.driver)}
        </Prop>,
        <Prop key="ro" label="Read only">
          {src.readOnly === true ? 'yes' : ''}
        </Prop>,
      )
      break
    default:
      break
  }
  return (
    <div className="grid gap-1 border-l pl-2">
      <span className="font-medium">{str(v.name)}</span>
      {rows.length > 0 && <PropertiesTable>{rows}</PropertiesTable>}
    </div>
  )
}

/**
 * VolumesSection lists a pod's volumes grouped by source type (spec
 * §6.6), each group collapsible with its count. Referenced ConfigMaps,
 * Secrets and claims are links.
 */
export function VolumesSection({ volumes, openRef }: { volumes: Obj[]; openRef: OpenRef }) {
  if (volumes.length === 0) return <p className="text-muted-foreground">No volumes</p>
  const groups = new Map<string, Obj[]>()
  for (const v of volumes) {
    const t = volumeType(v)
    groups.set(t, [...(groups.get(t) ?? []), v])
  }
  const ordered = [...groups.entries()].sort(([a], [b]) => groupRank(a) - groupRank(b) || a.localeCompare(b))
  return (
    <div className="grid gap-2">
      {ordered.map(([type, vols]) => (
        <Collapsible key={type} label={`${groupLabel(type)} (${vols.length})`} defaultOpen>
          {vols.map((v) => (
            <VolumeDetails key={str(v.name)} v={v} type={type} openRef={openRef} />
          ))}
        </Collapsible>
      ))}
    </div>
  )
}
