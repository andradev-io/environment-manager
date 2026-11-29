// Package realgopass holds the integration test of envmgr against a real
// gopass (age backend, generated identity, fake secrets) in a sandboxed home.
// It has no code outside its tests. The test runs only with
// ENVMGR_TEST_GOPASS=1 and then fails, rather than skips, when gopass is
// missing. How to run it and how the sandbox works: sandbox_test.go.
package realgopass
