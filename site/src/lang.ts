import { createContext, useContext } from 'react'
import { UI } from './content'
import type { Lang, Strings } from './content'

export const LangContext = createContext<{ lang: Lang; setLang: (lang: Lang) => void }>({ lang: 'en', setLang: () => {} })

/** The page language, its setter and its interface strings. */
export function useLang(): { lang: Lang; setLang: (lang: Lang) => void; t: Strings } {
  const value = useContext(LangContext)
  return { ...value, t: UI[value.lang] }
}
