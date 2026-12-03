//go:build !linux

package main

import "errors"

func ownedByRootWithGroup(string, int) error {
	return errors.New("the review seal is only available in a Linux guest")
}

func isReadOnlyMount(string) bool { return false }

func isRootOwned(string) bool { return false }
