import { useCallback, useEffect, useRef, useState } from 'react'
import { fetchMachine, fetchMachines } from '../api/client'
import type { Machine, MachineDetail } from '../api/types'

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
	machine: MachineDetail | null
	loading: boolean
	error: string | null
	refresh: () => void
}

export function useMachine(name: string): UseMachineResult {
	const [machine, setMachine] = useState<MachineDetail | null>(null)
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
				const res = await fetchMachine(name, controller.signal)
				if (!controller.signal.aborted && mountedRef.current) {
					setMachine(res)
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
	}, [name, trigger])

	return { machine, loading, error, refresh }
}