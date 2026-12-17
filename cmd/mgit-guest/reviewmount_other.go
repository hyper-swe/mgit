//go:build !linux

package main

import "errors"

func sealReviewMount(string, func() error) error {
	return errors.New("review mount requires a Linux guest")
}
