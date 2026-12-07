//go:build !linux && !darwin

package basecache

import "errors"

// GrantReviewerAccess is for the hosts that share a composed base with a
// review guest, which this one does not. Refs: FEAT-3.347.1.13
func GrantReviewerAccess(root string, uid, gid int) error {
	return errors.New("base cache: this host cannot grant a reviewer access to a composed base")
}
