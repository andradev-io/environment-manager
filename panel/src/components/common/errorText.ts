import { ApiError, TOTP_FAILURE_MESSAGE } from '../../api/http'
import { content } from '../../content'

// errorText turns a thrown error into the line a dialog shows. A failed
// TOTP re-check gets its own wording: a wrong or already used code (401)
// versus a re-check locked out for a while (429). Anything else shows the
// hub's own message.
export function errorText(err: unknown): string {
  const message = err instanceof Error ? err.message : String(err)
  if (message === TOTP_FAILURE_MESSAGE) {
    return err instanceof ApiError && err.status === 429 ? content.totp.lockedOut : content.totp.invalid
  }
  return message
}
