//go:build !linux

package main

import "errors"

func ownedByRootWithGroup(string, int) error {
	return errors.New("the review seal is only available in a Linux guest")
}

func isRootOwned(string) bool { return false }

func copyOwner(string, int, int) error { return errors.New("the review seal requires a Linux guest") }
