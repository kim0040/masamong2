package application

import (
	"fmt"
)

// probeCost is what one sent diagnostic request (the paid key proof, the vision probe) cost, settled
// by the same chain for both: the cost the provider reported wins; without one the parsed tokens bill
// at the price captured before dispatch; without usable usage at all — a valid answer that omits
// usage, or any error after the request was sent, the reply lost or the outcome ambiguous — a
// conservative charge stands in, so a sent request on a priced model never lands in the ledger as a
// silent $0. The chain overcharges a definitive refusal rather than undercharge an ambiguous one:
// the operator's own ledger erring strict is what keeps the monthly cap a real cap.
func probeCost(reported *float64, promptTokens, completionTokens int, basis modelPrice, basisKnown bool, conservativePrompt, conservativeOut int) (float64, bool) {
	if reported != nil {
		return *reported, false
	}
	p := basis.conservative()
	if promptTokens+completionTokens > 0 && basisKnown {
		return float64(promptTokens)*p.In + float64(completionTokens)*p.Out, true
	}
	if !basisKnown {
		return 0, false
	}
	return float64(conservativePrompt)*p.In + float64(conservativeOut)*p.Out, true
}

// probeAccountingError is a sent diagnostic whose spend row could not be written: the request already
// happened and was billed by the provider, but the monthly cap cannot count it. The action fails so the
// operator fixes the ledger before any further paid proof; it never marks the provider at fault.
type probeAccountingError struct {
	cost float64
	err  error
}

func (e *probeAccountingError) Error() string {
	return fmt.Sprintf("the paid request was already sent, but its spend of $%.6f is not recorded: %v", e.cost, e.err)
}

// recordProbeSpend writes one diagnostic's settled cost to the spend ledger. A write failure — or a
// ledger that cannot answer at all — is the accounting error the action fails with, never a silent skip.
func (s *Service) recordProbeSpend(kind string, cost float64) error {
	eng, err := s.MemoryEngine()
	if err != nil {
		s.probeSpendBroken.Store(true) // reads may keep working while writes fail: stop further uncounted POSTs
		return &probeAccountingError{cost: cost, err: err}
	}
	if err := eng.Store.AddSpend(kind, cost, 1); err != nil {
		s.probeSpendBroken.Store(true)
		return &probeAccountingError{cost: cost, err: err}
	}
	return nil
}
