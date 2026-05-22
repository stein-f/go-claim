package claim

import (
	"github.com/algorand/go-algorand-sdk/v2/crypto"
	"github.com/algorand/go-algorand-sdk/v2/transaction"
)

// BundleAsset is a single (asset, amount) pair inside a claim bundle.
// Use Amount = 1 for NFTs; for fungible ASAs supply the raw base-unit
// amount (no decimal scaling — the library does not introspect ASA
// decimals).
type BundleAsset struct {
	AssetID uint64
	Amount  uint64
}

// ClaimSpec describes one claim to create. Up to MaxAssetsPerClaim
// assets plus an optional ALGO bundle; at least one must be non-zero.
//
// Field semantics:
//
//   - Claimee:     base32 Algorand address. The bundle is locked to this
//                  recipient; only they can redeem it.
//   - Assets:      0..5 (assetId, amount) pairs. Duplicates are rejected.
//   - AlgoAmount:  µAlgo escrowed for the claim. Sent to the claimee on
//                  redeem via close-remainder; refunded to creator on cancel.
//   - CreatorFee:  µAlgo the claimee must pay the creator on redeem.
//                  0 = free claim.
//   - DeadlineUnix: 0 = open-ended (creator can cancel any time).
//                   >0 = committed mode; creator is locked out of cancel
//                   until latestTimestamp >= deadline. Must be in
//                   [now + MinClaimDuration, now + MaxClaimDuration].
type ClaimSpec struct {
	Claimee      string
	Assets       []BundleAsset
	AlgoAmount   uint64
	CreatorFee   uint64
	DeadlineUnix uint64
}

// CreatorAccount is the on-chain account that funds claim creation and
// is the recorded `creator` on every claim. Convenience type for
// constructing a Client from a mnemonic.
type CreatorAccount struct {
	Account crypto.Account
	Signer  transaction.TransactionSigner
}

// FactoryConfig is the live admin / fee state of the factory app.
// Read once at startup and stamp into create calls.
type FactoryConfig struct {
	Admin        string
	FeeRecipient string
	ClaimFee     uint64
}

// Result of one createClaim attempt.
//
// ChildAppID is the per-claim ClaimLogic app spawned by the factory
// (zero on error). TxIDs is the group's submitted transaction ids.
// Err is non-nil iff the txn group failed; for bulk runs the caller
// can keep processing or stop based on BulkOptions.StopOnError.
type Result struct {
	Spec       ClaimSpec
	ChildAppID uint64
	TxIDs      []string
	Cost       PlanCost
	Err        error
}

// PlanItem is the dry-run projection of a single ClaimSpec.
type PlanItem struct {
	Spec   ClaimSpec
	Cost   PlanCost
	Issues []Issue
}

// Plan aggregates a bulk dry-run.
//
// UnoptedInAssets lists asset ids that appear in at least one spec but
// are not currently opted-in on the factory. Caller should run Optin /
// EnsureOptins for these before BulkCreate, or pass EnsureOptins: true.
type Plan struct {
	Items            []PlanItem
	UnoptedInAssets  []uint64
	TotalPlatformFee uint64
	TotalLockedMBR   uint64
	TotalChildFund   uint64
	TotalAlgoBundle  uint64
	GrandTotal       uint64
	Issues           []Issue // global, non-per-row issues (e.g. balance too low)
}

// HasBlockingIssues reports whether any row has an issue with
// Severity = SeverityError. Bulk runs will refuse to submit unless
// these are resolved or forced.
func (p Plan) HasBlockingIssues() bool {
	for _, it := range p.Items {
		for _, is := range it.Issues {
			if is.Severity == SeverityError {
				return true
			}
		}
	}
	for _, is := range p.Issues {
		if is.Severity == SeverityError {
			return true
		}
	}
	return false
}

// Issue is a validation finding from PlanBulk.
type Issue struct {
	Severity Severity
	Code     string
	Message  string
	Index    int // row index in the input specs slice, -1 for global
}

type Severity int

const (
	SeverityError Severity = iota
	SeverityWarning
)

func (s Severity) String() string {
	switch s {
	case SeverityWarning:
		return "warning"
	default:
		return "error"
	}
}

// BulkOptions controls BulkCreate behavior.
type BulkOptions struct {
	// EnsureOptins, if true, opts the factory into every distinct asset
	// referenced by the input specs that isn't already opted-in.
	// Performed before any createClaim submission, one optin per group.
	EnsureOptins bool

	// StopOnError aborts the bulk run on the first failed createClaim.
	// If false, the run continues and per-row errors land in Result.Err.
	StopOnError bool

	// OnResult, if set, is called synchronously after each per-row
	// attempt completes. Useful for progress reporting in long batches.
	OnResult func(index int, total int, r Result)

	// DryRun skips actual txn submission. Returns Results with zero
	// ChildAppID + TxIDs and per-row Cost populated.
	DryRun bool
}
