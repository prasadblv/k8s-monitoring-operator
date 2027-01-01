//go:build !kyverno

package external

import (
	"fmt"

	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// KyvernoAdapterName is the adapter name used by SecurityPolicyEvaluator CRDs
// and the OperatorConfig spi.kyverno toggle. The adapter itself is compiled
// only with the kyverno build tag; this stub keeps the name registered so a
// CRD referencing it fails closed with a clear reason.
const KyvernoAdapterName = "kyverno"

func init() {
	RegisterAdapter(KyvernoAdapterName, func(opts AdapterOptions) (spi.Evaluator, error) {
		return nil, fmt.Errorf("%w: Kyverno adapter (rebuild with -tags kyverno)", ErrAdapterNotCompiled)
	})
}
