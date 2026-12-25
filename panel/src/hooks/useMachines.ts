import { useCallback, useEffect, useRef, useState } from 'react'
import { fetchMachine, fetchMachines } from '../api/client'
import type { HostsResult, Machine, MachineDetail } from '../api/types'
import { errorText } from '../components/common/errorText'

interface UseMachinesResult {
	machines: Machine[]
	loading: boolean
	error: string | null
	refresh: () => void
}

export function useMachines(): UseMachinesResult {
	const [machines, setMachines] = useState<Machine[]>([])
	const [loading, setLoading] = useState(true)
	const [error, setError] = useState<string | null>(null)
	const [trigger, setTrigger] = useState(0)
	const abortRef = useRef<AbortController | null>(null)
	const mountedRef = useRef(true)

	const refresh = useCallback(() => {
		setTrigger((t) => t + 1)
	}, [])

	useEffect(() => {
		mountedRef.current = true
		return () => {
			mountedRef.current = false
		}
	}, [])

	useEffect(() => {
		const controller = new AbortController()
		abortRef.current?.abort()
		abortRef.current = controller

		void (async () => {
			try {
				const res = await fetchMachines(controller.signal)
				if (!controller.signal.aborted && mountedRef.current) {
					setMachines(res.machines)
					setError(null)
					setLoading(false)
				}
			} catch (err) {
				if (!controller.signal.aborted && mountedRef.current) {
					setError(err instanceof Error ? err.message : String(err))
					setLoading(false)
				}
			}
		})()

		return () => {
			controller.abort()
		}
	}, [trigger])

	return { machines, loading, error, refresh }
}

interface UseMachineResult {
	// machine is the last good read of the machine named; a failed later
	// read keeps it, and says so in error.
	machine: MachineDetail | null
	loading: boolean
	error: string | null
	refresh: () => void
}

// useMachine reads one machine and reads it again on refresh. A failed read
// never drops the last good one: a page that reloads the machine in the
// background (after a write, or while it waits for a newer inventory) keeps
// what it shows, and error says the last read failed. Both are kept per
// name, so another machine's page never shows this one's.
export function useMachine(name: string): UseMachineResult {
	const [loaded, setLoaded] = useState<{ name: string; machine: MachineDetail } | null>(null)
	const [failure, setFailure] = useState<{ name: string; error: string } | null>(null)
	const [trigger, setTrigger] = useState(0)
	const abortRef = useRef<AbortController | null>(null)
	const mountedRef = useRef(true)

	const refresh = useCallback(() => {
		setTrigger((t) => t + 1)
	}, [])

	useEffect(() => {
		mountedRef.current = true
		return () => {
			mountedRef.current = false
		}
	}, [])

	useEffect(() => {
		const controller = new AbortController()
		abortRef.current?.abort()
		abortRef.current = controller

		void (async () => {
			try {
				const res = await fetchMachine(name, controller.signal)
				if (!controller.signal.aborted && mountedRef.current) {
					setLoaded({ name, machine: res })
					setFailure(null)
				}
			} catch (err) {
				if (!controller.signal.aborted && mountedRef.current) {
					setFailure({ name, error: err instanceof Error ? err.message : String(err) })
				}
			}
		})()

		return () => {
			controller.abort()
		}
	}, [name, trigger])

	const machine = loaded !== null && loaded.name === name ? loaded.machine : null
	const error = failure !== null && failure.name === name ? failure.error : null
	// Loading until the first read of this name answered.
	const loading = machine === null && error === null
	return { machine, loading, error, refresh }
}

interface UseHostsWriteResult {
	loading: boolean
	error: string | null
	result: HostsResult | null
	run: (fn: () => Promise<{ ok: boolean; hosts?: HostsResult }>) => Promise<void>
	clear: () => void
}

// useHostsWrite runs one hosts write call (apply/unapply/add/remove/group
// toggle) with loading and error state, keeping the child's HostsResult
// (diff/backup/warning metadata, never profile values) for display.
export function useHostsWrite(): UseHostsWriteResult {
	const [loading, setLoading] = useState(false)
	const [error, setError] = useState<string | null>(null)
	const [result, setResult] = useState<HostsResult | null>(null)
	const mountedRef = useRef(true)

	useEffect(() => {
		mountedRef.current = true
		return () => {
			mountedRef.current = false
		}
	}, [])

	const run = async (fn: () => Promise<{ ok: boolean; hosts?: HostsResult }>) => {
		setLoading(true)
		setError(null)
		setResult(null)
		try {
			const res = await fn()
			if (mountedRef.current && res.hosts) {
				setResult(res.hosts)
			}
		} catch (err) {
			if (mountedRef.current) {
				// A wrong or replayed code on apply/unapply is a message here,
				// not a logout.
				setError(errorText(err))
			}
		} finally {
			if (mountedRef.current) {
				setLoading(false)
			}
		}
	}

	const clear = useCallback(() => {
		setError(null)
		setResult(null)
		setLoading(false)
	}, [])

	return { loading, error, result, run, clear }
}
