package guestbase

import "time"

// pullRetryDelays are the waits before each further attempt of a registry
// request that failed in a way another attempt can mend. Refs: MGIT-145
var pullRetryDelays = []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}
