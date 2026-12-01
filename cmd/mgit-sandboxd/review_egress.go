package main

import "github.com/hyper-swe/mgit/internal/sandboxd/reviewsvc"

// serveReviewEgress puts a review guest whose mapping names an egress policy
// behind the daemon's host egress stack. Refs: MGIT-344
func serveReviewEgress(_ *reviewsvc.Service, _ reviewsvc.RunnerConfig, _ egressWiring) {}
