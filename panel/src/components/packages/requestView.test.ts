import { describe, it, expect } from 'vitest'
import { requestStepper, shortId, timeText } from './requestView'
import type { PackageRequest } from '../../api/phaseF'
import { PLAN_ID, linuxPlan } from './packagesFixtures'

type Stage = Pick<PackageRequest, 'state' | 'approved' | 'plan' | 'draftedBy' | 'lastHeardAt'>

function stage(state: string, over: Partial<Stage> = {}): Stage {
	return { state: state as PackageRequest['state'], approved: false, plan: null, ...over } as Stage
}

const plan = linuxPlan as unknown as PackageRequest['plan']

// zeroStepPlan is a plan with nothing to approve: its one item was decided
// with the given status, and it has no install step (design note section 4,
// "Zero steps").
function zeroStepPlan(status: string): PackageRequest['plan'] {
	return {
		planId: PLAN_ID,
		items: [{ name: 'git', status, manager: 'apt', id: 'git', bucket: '', elevated: false, sudo: false }],
		steps: { install: 0, sudoValidate: false, refresh: false, sudoDrop: false },
	} as unknown as PackageRequest['plan']
}

const completed = (s: Stage) => requestStepper(s).steps.map((step) => step.completed)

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

	it('never marks the approval step of a plan with nothing to approve, which ends at once', () => {
		// Zero steps: nothing to install, needs a person (no run), a failed check.
		const nothing = requestStepper(stage('finished', { plan: zeroStepPlan('present') }))
		expect(nothing.steps.map((s) => s.completed)).toEqual([true, true, false, false, true])
		expect(nothing.steps[4]).toEqual({ label: 'Finished', completed: true, error: false })
		expect(completed(stage('finished', { plan: zeroStepPlan('needs_person') }))).toEqual([true, true, false, false, true])
		const check = requestStepper(stage('failed', { plan: zeroStepPlan('failed') }))
		expect(check.steps.map((s) => s.completed)).toEqual([true, true, false, false, true])
		expect(check.steps[4]).toMatchObject({ label: 'Failed', error: true })
		// A plan that does not say how many steps it has is not taken as one
		// that waited for approval.
		const unsaid = { ...linuxPlan, steps: null } as unknown as PackageRequest['plan']
		expect(completed(stage('rejected', { plan: unsaid }))).toEqual([true, true, false, false, true])
	})

	it('marks the approval step of a plan with install steps that ended before it ran', () => {
		for (const state of ['rejected', 'expired', 'cancelled', 'plan_changed']) {
			expect(completed(stage(state, { plan })), state).toEqual([true, true, true, false, true])
		}
		// A run means it was planned and approved, whatever the plan says.
		expect(completed(stage('failed', { approved: true }))).toEqual([true, true, true, true, true])
		// Planning that failed, or a request cancelled before its plan.
		expect(completed(stage('failed'))).toEqual([true, false, false, false, true])
	})

	it('shows a draft that ended on the hub as held, never as requested', () => {
		const draft = { draftedBy: 'token:ci' }
		for (const ended of [stage('cancelled', draft), stage('expired', draft)]) {
			const view = requestStepper(ended)
			expect(view.steps[0].label, ended.state).toBe('Held')
			expect(completed(ended), ended.state).toEqual([false, false, false, false, true])
		}
		// A draft that was sent: the hub set lastHeardAt at the send.
		const sent = stage('cancelled', { ...draft, lastHeardAt: '2026-12-09T09:00:00Z' })
		expect(requestStepper(sent).steps[0].label).toBe('Requested')
		expect(completed(sent)).toEqual([true, false, false, false, true])
		// A request the admin made was sent when it was made.
		expect(completed(stage('cancelled', { lastHeardAt: '2026-12-09T09:00:00Z' }))).toEqual([true, false, false, false, true])
	})

	it('puts a state it does not know on the first step, inherited object keys included', () => {
		for (const state of ['paused', 'constructor', '__proto__', 'toString', 'hasOwnProperty']) {
			const view = requestStepper(stage(state))
			expect(view.active, state).toBe(0)
			expect(view.steps.map((s) => s.completed), state).toEqual([false, false, false, false, false])
		}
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
