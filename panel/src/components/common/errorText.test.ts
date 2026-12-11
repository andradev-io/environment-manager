import { describe, it, expect } from 'vitest'
import { errorText } from './errorText'
import { ApiError } from '../../api/http'

describe('errorText', () => {
	it('explains a wrong or already used TOTP code (401)', () => {
		expect(errorText(new ApiError(401, 'invalid TOTP code'))).toBe(
			'Wrong or already used code (invalid TOTP code). Each code works once: wait for the next one and try again.',
		)
	})

	it('says a TOTP lockout (429) may have ended the session', () => {
		// The hub ends the session on its fifth wrong code in a row and answers
		// 429; a lock on the address answers 429 too, with the session kept.
		const text = errorText(new ApiError(429, 'invalid TOTP code'))
		expect(text).toBe(
			'Too many wrong codes (invalid TOTP code). Five wrong codes in a row end your session: sign in again when the panel asks. If it does not, wait up to a minute, then try again with a new code.',
		)
	})

	it('shows any other error as the hub wrote it', () => {
		expect(errorText(new ApiError(409, 'agent is offline'))).toBe('agent is offline')
		expect(errorText(new ApiError(429, 'too many requests'))).toBe('too many requests')
		expect(errorText('plain')).toBe('plain')
	})
})
