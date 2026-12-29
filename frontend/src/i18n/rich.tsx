import { Fragment, type ReactNode } from 'react'
import { t, type MessageKey } from './index'

// Text mit eingebetteten Elementen: tn('key', { link: <a …>…</a> }).
export function tn(key: MessageKey, parts: Record<string, ReactNode>): ReactNode {
  const text = t(key)
  const out: ReactNode[] = []
  let last = 0
  text.replace(/\{(\w+)\}/g, (m, k: string, idx: number) => {
    out.push(text.slice(last, idx))
    out.push(k in parts ? <Fragment key={idx}>{parts[k]}</Fragment> : m)
    last = idx + m.length
    return m
  })
  out.push(text.slice(last))
  return <>{out}</>
}
