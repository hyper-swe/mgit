//go:build !unix

package treefs

// nonBlock has no use where a folder cannot hold a pipe.
const nonBlock = 0
