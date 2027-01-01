//go:build !opa_gatekeeper

package external

import (
	"fmt"

	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// OPAAdapterName is the adapter name used by SecurityPolicyEvaluator CRDs and
// the OperatorConfig spi.opaGatekeeper toggle. The adapter itself is compiled
// only with the opa_gatekeeper build tag; this stub keeps the name registered
// so a CRD referencing it fails closed with a clear reason.
const OPAAdapterName = "opa-gatekeeper"

func init() {
	RegisterAdapter(OPAAdapterName, func(opts AdapterOptions) (spi.Evaluator, error) {
		return nil, fmt.Errorf("%w: OPA Gatekeeper adapter (rebuild with -tags opa_gatekeeper)", ErrAdapterNotCompiled)
	})
}
