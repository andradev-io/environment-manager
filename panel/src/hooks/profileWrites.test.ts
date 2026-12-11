import { describe, it, expect } from 'vitest'
import { applyWrites, forgetWrites, pendingWrites, recordWrite } from './profileWrites'
import type { ProfileWrite } from './profileWrites'
import type { ProfileDetailResponse } from '../api/types'

// A read as the hub answers it: varNames sorted, or null from a machine that
// sent a Go nil slice.
const read: ProfileDetailResponse = {
	name: 'dev',
	instances: [
		{ machine: 'laptop', varNames: ['API_KEY', 'TOKEN'], hostsEntryCount: 0, remoteWritten: false, hasReferences: false, locked: false },
		{ machine: 'old-box', varNames: null, hostsEntryCount: 2, remoteWritten: true, hasReferences: false, locked: false },
	],
}

const set = (machine: string, variable: string, profile = 'dev'): ProfileWrite => ({ kind: 'set', profile, machine, variable })
const unset = (machine: string, variable: string, profile = 'dev'): ProfileWrite => ({ kind: 'unset', profile, machine, variable })
const del = (machine: string, profile = 'dev'): ProfileWrite => ({ kind: 'delete', profile, machine })

function varNames(profile: ProfileDetailResponse): Record<string, string[] | null> {
	return Object.fromEntries(profile.instances.map((i) => [i.machine, i.varNames]))
}

describe('profile writes laid over a read', () => {
	it('returns the read itself when no write is on its profile', () => {
		expect(applyWrites(read, [])).toBe(read)
		expect(applyWrites(read, [set('laptop', 'NEW', 'prod')])).toBe(read)
	})

	it('adds a set variable in sorted place, on its machine only, null lists included', () => {
		const shown = applyWrites(read, [set('laptop', 'DB_URL'), set('old-box', 'A')])
		expect(varNames(shown)).toEqual({ laptop: ['API_KEY', 'DB_URL', 'TOKEN'], 'old-box': ['A'] })
		// The read itself is left as it was.
		expect(varNames(read)).toEqual({ laptop: ['API_KEY', 'TOKEN'], 'old-box': null })
	})

	it('takes an unset variable off and a deleted machine out', () => {
		expect(varNames(applyWrites(read, [unset('laptop', 'TOKEN')]))).toEqual({ laptop: ['API_KEY'], 'old-box': null })
		expect(applyWrites(read, [del('old-box')]).instances.map((i) => i.machine)).toEqual(['laptop'])
	})

	it('keeps only the last write on a variable, and a delete replaces every write on its machine', () => {
		let writes = recordWrite([], set('laptop', 'X'))
		writes = recordWrite(writes, unset('laptop', 'X'))
		expect(writes).toEqual([unset('laptop', 'X')])
		expect(varNames(applyWrites(read, writes)).laptop).toEqual(['API_KEY', 'TOKEN'])

		writes = recordWrite(writes, set('laptop', 'Y'))
		writes = recordWrite(writes, set('old-box', 'Y'))
		writes = recordWrite(writes, del('laptop'))
		expect(writes).toEqual([set('old-box', 'Y'), del('laptop')])
	})

	it('forgets the writes on one variable, or on a machine\'s whole profile', () => {
		const writes = [set('laptop', 'X'), unset('laptop', 'Y'), set('old-box', 'X'), set('laptop', 'X', 'prod')]
		expect(forgetWrites(writes, 'dev', 'laptop', 'X')).toEqual([unset('laptop', 'Y'), set('old-box', 'X'), set('laptop', 'X', 'prod')])
		expect(forgetWrites(writes, 'dev', 'laptop')).toEqual([set('old-box', 'X'), set('laptop', 'X', 'prod')])
		expect(forgetWrites([del('laptop')], 'dev', 'laptop', 'X')).toEqual([])
	})

	it('keeps a write until a read shows it, and drops writes on other profiles', () => {
		const writes = [set('laptop', 'NEW'), set('laptop', 'API_KEY'), unset('laptop', 'TOKEN'), unset('laptop', 'GONE'), del('old-box'), del('nowhere'), set('laptop', 'X', 'prod')]
		expect(pendingWrites(read, writes)).toEqual([set('laptop', 'NEW'), unset('laptop', 'TOKEN'), del('old-box')])
	})
})
