import { useCallback, useEffect, useRef, useState } from 'react'
import { fetchProfile, fetchProfiles, revealValue } from '../api/client'
import type { ProfileDetailResponse, ProfileSummary, RevealRequest } from '../api/types'
import { errorText } from '../components/common/errorText'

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
	profile: ProfileDetailResponse | null
	loading: boolean
	error: string | null
	refresh: () => void
}

export function useProfile(name: string): UseProfileResult {
	const [profile, setProfile] = useState<ProfileDetailResponse | null>(null)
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
				const res = await fetchProfile(name, controller.signal)
				if (!controller.signal.aborted && mountedRef.current) {
					setProfile(res)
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

	return { profile, loading, error, refresh }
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
	run: (fn: (signal: AbortSignal) => Promise<unknown>) => Promise<void>
	clear: () => void
}

// useProfileWrite runs one write call (set/unset/delete) with loading, error
// and completion state for the write dialogs.
export function useProfileWrite(): UseProfileWriteResult {
	const [loading, setLoading] = useState(false)
	const [error, setError] = useState<string | null>(null)
	const [done, setDone] = useState(false)
	const abortRef = useRef<AbortController | null>(null)

	const run = async (fn: (signal: AbortSignal) => Promise<unknown>) => {
		abortRef.current?.abort()
		const controller = new AbortController()
		abortRef.current = controller
		setLoading(true)
		setError(null)
		setDone(false)
		try {
			await fn(controller.signal)
			if (!controller.signal.aborted) {
				setDone(true)
				setLoading(false)
			}
		} catch (err) {
			if (!controller.signal.aborted) {
				setError(err instanceof Error ? err.message : String(err))
				setLoading(false)
			}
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