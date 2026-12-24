import '@testing-library/jest-dom/vitest'
import { configure } from '@testing-library/react'

// The first render of a test file can take over a second on a busy machine;
// findBy* and waitFor give up after one second by default.
configure({ asyncUtilTimeout: 5_000 })
