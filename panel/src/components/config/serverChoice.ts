import { useState } from 'react'
import type { SavedServer } from '../../api/configServers'
import { useConfigServers } from '../../hooks/useConfigServers'

// OTHER is the list's "Another server" entry. No saved server can have this
// name (a name starts with a letter or digit).
export const OTHER = '-other'

export interface ServerChoice {
  // server is what the dialog sends: the chosen server's URL, or what was
  // typed.
  server: string
  servers: readonly SavedServer[]
  loading: boolean
  failed: boolean
  picked: string
  typed: string
  pick: (name: string) => void
  type: (server: string) => void
  // stay keeps the URL field the admin is in when the list arrives late.
  stay: () => void
}

// useServerChoice holds the server of the attach dialog: one saved on the
// parent, or one typed in. current is the server of a source being changed.
// Until the admin picks or types, the saved server of that source is chosen,
// or for a new source (current undefined) the default one; being in the URL
// field keeps "Another server" even when the list arrives later.
export function useServerChoice(current: string | undefined): ServerChoice {
  const { servers, loading, error } = useConfigServers()
  const [typed, setTyped] = useState(current ?? '')
  const [choice, setChoice] = useState<string | null>(null)
  const first = servers.find((s) => (current === undefined ? s.default : s.url === current))
  const saved = choice === null ? first : servers.find((s) => s.name === choice)
  return {
    server: saved?.url ?? typed,
    servers,
    loading,
    failed: error !== null,
    picked: saved?.name ?? OTHER,
    typed,
    pick: setChoice,
    type: (server) => {
      setChoice(OTHER)
      setTyped(server)
    },
    stay: () => setChoice(OTHER),
  }
}
