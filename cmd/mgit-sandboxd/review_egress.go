package main

import "github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"

// serveReviewEgress puts a review guest whose mapping names an egress policy
// behind the daemon's host egress stack. rs is nil where the daemon serves no
// review run. wired.Review is nil where the build has no host stack, and such a
// review guest then gets no network. Refs: MGIT-344
func serveReviewEgress(rs *reviewsvc.Service, cfg reviewsvc.RunnerConfig, wired egressWiring) {
	if rs == nil || wired.Review == nil {
		return
	}
	cfg.Egress = wired.Review
	rs.WithRunner(cfg)
}
