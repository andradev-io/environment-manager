import { useEffect, useState } from 'react'
import type { ReactNode } from 'react'
import { LANGS, UI, detectLang } from '../../content'
import type { Lang } from '../../content'
import { LangContext } from '../../lang'

const KEY = 'envmgr-lang'

// Storage can be blocked; the choice then lasts for the visit only.
const stored = () => {
  try {
    return localStorage.getItem(KEY)
  } catch {
    return null
  }
}

/** Holds the language of the whole page and remembers the choice. */
export function LangProvider({ children }: { children: ReactNode }) {
  const [lang, setState] = useState<Lang>(() => detectLang(stored(), navigator.language))

  useEffect(() => {
    document.documentElement.lang = LANGS.find((l) => l.id === lang)?.htmlLang ?? 'en'
    document.title = UI[lang].pageTitle
  }, [lang])

  const setLang = (next: Lang) => {
    setState(next)
    try {
      localStorage.setItem(KEY, next)
    } catch {
      // see stored()
    }
  }

  return <LangContext value={{ lang, setLang }}>{children}</LangContext>
}
