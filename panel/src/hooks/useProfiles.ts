import { useCallback, useEffect, useRef, useState } from 'react'
import { fetchProfile, fetchProfiles, revealValue } from '../api/client'
import { ApiError } from '../api/http'
import type { ProfileDetailResponse, ProfileSummary, RevealRequest } from '../api/types'
import { errorText } from '../components/common/errorText'
import { applyWrites, forgetWrites, pendingWrites, recordWrite } from './profileWrites'
import type { ProfileWrite } from './profileWrites'

interface UseProfilesResult {
	profiles: ProfileSummary[]
	loading: boolean
	error: string | null
	refresh: () => void
}

export function useProfiles(): UseProfilesResult {
	const [profiles, setProfiles] = useState<ProfileSummary[]>([])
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
				const res = await fetchProfiles(controller.signal)
				if (!controller.signal.aborted && mountedRef.current) {
					setProfiles(res.profiles)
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

	return { profiles, loading, error, refresh }
}

interface UseProfileResult {
	// profile is the hub's last read with the confirmed writes it does not
	// show yet laid over it (see profileWrites.ts).
	profile: ProfileDetailResponse | null
	loading: boolean
	error: string | null
	refresh: () => void
	// noteWrite records a write the hub answered with a 2xx, so the page
	// shows it at once, before the machine's new inventory reaches the hub.
	noteWrite: (write: ProfileWrite) => void
	// forgetWrites drops what was recorded on one variable (on the machine's
	// whole profile without a variable) after a write there failed: the page
	// then shows what the hub reads.
	forgetWrites: (profile: string, machine: string, variable?: string) => void
}

interface ProfileState {
	// read is the profile as the hub last answered it.
	read: ProfileDetailResponse | null
	// writes are the confirmed writes the read does not show yet.
	writes: ProfileWrite[]
	loading: boolean
	error: string | null
}

export function useProfile(name: string): UseProfileResult {
	const [state, setState] = useState<ProfileState>({ read: null, writes: [], loading: true, error: null })
	const [trigger, setTrigger] = useState(0)
	const abortRef = useRef<AbortController | null>(null)
	const mountedRef = useRef(true)

	const refresh = useCallback(() => {
		setTrigger((t) => t + 1)
	}, [])

	const noteWrite = useCallback((write: ProfileWrite) => {
		setState((prev) => ({ ...prev, writes: recordWrite(prev.writes, write) }))
	}, [])

	const dropWrites = useCallback((profile: string, machine: string, variable?: string) => {
		setState((prev) => ({ ...prev, writes: forgetWrites(prev.writes, profile, machine, variable) }))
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
				const res = await fetchProfile(name, controller.signal)
				if (!controller.signal.aborted && mountedRef.current) {
					setState((prev) => ({ read: res, writes: pendingWrites(res, prev.writes), loading: false, error: null }))
				}
			} catch (err) {
				if (!controller.signal.aborted && mountedRef.current) {
					setState((prev) => {
						// The hub answers 404 once no machine holds the profile. When
						// it was on screen (a delete from this page took it off its
						// last machine), the page shows it on no machine instead of
						// an error.
						if (prev.read?.name === name && err instanceof ApiError && err.status === 404) {
							const gone: ProfileDetailResponse = { name, instances: [] }
							return { read: gone, writes: pendingWrites(gone, prev.writes), loading: false, error: null }
						}
						return { ...prev, loading: false, error: err instanceof Error ? err.message : String(err) }
					})
				}
			}
		})()

		return () => {
			controller.abort()
		}
	}, [name, trigger])

	const profile = state.read ? applyWrites(state.read, state.writes) : null
	return { profile, loading: state.loading, error: state.error, refresh, noteWrite, forgetWrites: dropWrites }
}

interface UseRevealResult {
	value: string | null
	loading: boolean
	error: string | null
	reveal: (data: RevealRequest) => Promise<void>
	clear: () => void
}

export function useReveal(): UseRevealResult {
	const [value, setValue] = useState<string | null>(null)
	const [loading, setLoading] = useState(false)
	const [error, setError] = useState<string | null>(null)
	const abortRef = useRef<AbortController | null>(null)

	const revealFn = async (data: RevealRequest) => {
		abortRef.current?.abort()
		const controller = new AbortController()
		abortRef.current = controller

		setLoading(true)
		setError(null)
		setValue(null)

		try {
			const res = await revealValue(data, controller.signal)
			if (!controller.signal.aborted) {
				setValue(res.value)
				setLoading(false)
			}
		} catch (err) {
			if (!controller.signal.aborted) {
				// A wrong or replayed code is a dialog message, not a logout.
				setError(errorText(err))
				setLoading(false)
			}
		}
	}

	const clear = () => {
		abortRef.current?.abort()
		setValue(null)
		setError(null)
		setLoading(false)
	}

	return { value, loading, error, reveal: revealFn, clear }
}

interface UseProfileWriteResult {
	loading: boolean
	error: string | null
	done: boolean
	// run never throws: it resolves true when the write succeeded, false when
	// it failed or was cancelled, and keeps the outcome in loading, error and
	// done.
	run: (fn: (signal: AbortSignal) => Promise<unknown>) => Promise<boolean>
	clear: () => void
}

// useProfileWrite runs one write call (set/unset/delete) with loading, error
// and completion state for the write dialogs.
export function useProfileWrite(): UseProfileWriteResult {
	const [loading, setLoading] = useState(false)
	const [error, setError] = useState<string | null>(null)
	const [done, setDone] = useState(false)
	const abortRef = useRef<AbortController | null>(null)

	const run = async (fn: (signal: AbortSignal) => Promise<unknown>): Promise<boolean> => {
		abortRef.current?.abort()
		const controller = new AbortController()
		abortRef.current = controller
		setLoading(true)
		setError(null)
		setDone(false)
		try {
			await fn(controller.signal)
			if (controller.signal.aborted) {
				return false
			}
			setDone(true)
			setLoading(false)
			return true
		} catch (err) {
			if (!controller.signal.aborted) {
				setError(err instanceof Error ? err.message : String(err))
				setLoading(false)
			}
			return false
		}
	}

	const clear = () => {
		abortRef.current?.abort()
		setLoading(false)
		setError(null)
		setDone(false)
	}

	return { loading, error, done, run, clear }
}