package controller

import (
	"k8s.io/client-go/util/workqueue"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// controllerOptions builds controller.Options with the supplied typed rate
// limiter.
func controllerOptions(limiter workqueue.TypedRateLimiter[reconcile.Request]) ctrlcontroller.Options {
	return ctrlcontroller.Options{RateLimiter: limiter}
}
