//go:build !windows

package service

import "errors"

// noRunKey stands in for the Run key where there is none.
type noRunKey struct{}

func userRunKey() runValues { return noRunKey{} }

func (noRunKey) Get(string) (string, bool, error) { return "", false, nil }
func (noRunKey) Set(string, string) error {
	return errors.New("only Windows has a sign-in entry")
}
func (noRunKey) Delete(string) error { return nil }
