import { describe, it, expect } from 'vitest'
import { requestStepper, shortId, timeText } from './requestView'
import type { PackageRequest } from '../../api/phaseF'
import { linuxPlan } from './packagesFixtures'

type Stage = Pick<PackageRequest, 'state' | 'approved' | 'plan'>

function stage(state: string, over: Partial<Stage> = {}): Stage {
	return { state: state as PackageRequest['state'], approved: false, plan: null, ...over } as Stage
}

const plan = linuxPlan as unknown as PackageRequest['plan']

describe('requestStepper', () => {
	it('walks an open request through requested (or held), planning, approval and running', () => {
		const open: [Stage, number, string][] = [
			[stage('held'), 0, 'Held'],
			[stage('requested'), 0, 'Requested'],
			[stage('planning'), 1, 'Requested'],
			[stage('awaiting_approval', { plan }), 2, 'Requested'],
			[stage('running', { plan, approved: true }), 3, 'Requested'],
		]
		for (const [s, active, first] of open) {
			const view = requestStepper(s)
			expect(view.active, s.state).toBe(active)
			expect(view.steps.map((step) => step.label), s.state).toEqual([first, 'Planning', 'Waiting for approval at the machine', 'Running', 'Ended'])
			expect(view.steps.map((step) => step.completed), s.state).toEqual([0, 1, 2, 3, 4].map((i) => i < active))
			expect(view.steps.some((step) => step.error), s.state).toBe(false)
		}
	})

	it('ends on the last step, marking only the steps a final request is known to have passed', () => {
		const finished = requestStepper(stage('finished', { plan, approved: true }))
		expect(finished.active).toBe(4)
		expect(finished.steps.map((s) => s.completed)).toEqual([true, true, true, true, true])
		expect(finished.steps[4]).toEqual({ label: 'Finished', completed: true, error: false })

		const rejected = requestStepper(stage('rejected', { plan }))
		expect(rejected.steps.map((s) => s.completed)).toEqual([true, true, true, false, true])
		expect(rejected.steps[4]).toEqual({ label: 'Rejected', completed: true, error: true })

		const cancelled = requestStepper(stage('cancelled'))
		expect(cancelled.steps.map((s) => s.completed)).toEqual([true, false, false, false, true])
		expect(cancelled.steps[4]).toMatchObject({ label: 'Cancelled', error: true })

		const failed = requestStepper(stage('failed', { plan, approved: true }))
		expect(failed.steps.map((s) => s.completed)).toEqual([true, true, true, true, true])
		expect(failed.steps[4]).toMatchObject({ label: 'Failed', error: true })
	})

	it('puts a state it does not know on the first step', () => {
		expect(requestStepper(stage('paused')).active).toBe(0)
	})
})

describe('request view helpers', () => {
	it('shortens an id to its first 8 digits', () => {
		expect(shortId('a1b2c3d4e5f60718293a4b5c6d7e8f90')).toBe('a1b2c3d4')
	})

	it('shows a time that does not parse as a dash', () => {
		expect(timeText('2026-12-09T09:00:00Z')).not.toBe('—')
		for (const bad of ['', 'yesterday', null, undefined, 7]) {
			expect(timeText(bad), String(bad)).toBe('—')
		}
	})
})
