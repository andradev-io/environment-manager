import { vi } from 'vitest'

// Test helper: answers fetch calls from a table of "METHOD /path" routes, so
// page tests run the real API client and hooks against server-shaped JSON.

export type RouteHandler = (init: RequestInit | undefined) => Response | Promise<Response>

export function jsonResponse(body: unknown, status = 200): Response {
	return {
		ok: status >= 200 && status < 300,
		status,
		statusText: status === 200 ? 'OK' : 'Error',
		json: async () => body,
	} as Response
}

// pending never settles: the request stays in flight.
export function pending(): Promise<Response> {
	return new Promise<Response>(() => {})
}

// routeFetch replaces the global fetch with the route table. An unknown
// route fails the request loudly with the method and path.
export function routeFetch(routes: Record<string, RouteHandler>) {
	vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
		const key = `${init?.method ?? 'GET'} ${String(input)}`
		const handler = routes[key]
		if (!handler) {
			throw new Error(`unexpected request: ${key}`)
		}
		return handler(init)
	}))
}

// callsTo lists the bodies sent to one route, parsed as JSON.
export function callsTo(key: string): unknown[] {
	return vi.mocked(fetch).mock.calls
		.filter(([input, init]) => `${init?.method ?? 'GET'} ${String(input)}` === key)
		.map(([, init]) => (init?.body ? JSON.parse(init.body as string) : undefined))
}
