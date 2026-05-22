package claim

// Constants mirroring ComposableClaim.algo.ts. The AVM doesn't expose
// consensus values via globals to the client, so the contract bakes
// them in and we mirror them here. Update both if the protocol ever
// changes these (it won't, in practice — a redeploy would be needed).
const (
	// MaxAssetsPerClaim is the structural cap on bundle size, enforced
	// by the contract's StaticArray<AssetSlot, 5> bundle arg.
	MaxAssetsPerClaim = 5

	globalMinBalance     uint64 = 100_000
	assetOptInMinBalance uint64 = 100_000

	// Child schema MBR: 13 uints + 2 byte slices (creator, claimee).
	childNumUints       = 13
	childNumByteSlices  = 2
	schemaMBRPerUint    uint64 = 28_500
	schemaMBRPerByteSlc uint64 = 50_000
	childSchemaMBR             = schemaMBRPerUint*childNumUints + schemaMBRPerByteSlc*childNumByteSlices

	// Per-asset state box MBR (factory keeps asset opt-in tracking
	// in a BoxMap<AssetID, AssetState>).
	assetStateBoxMBR uint64 = 22_500

	// claimLockedAmount is what the factory holds in its own account
	// per live claim (base + child schema MBR). Refunded to creator
	// on claim or cancel.
	claimLockedAmount = globalMinBalance + childSchemaMBR

	// OptinPmt is what the optin caller sends to the factory: opt-in
	// MBR + per-asset state-box MBR. Refunded by closeOptin when the
	// last claim referencing the asset settles.
	OptinPmt = assetOptInMinBalance + assetStateBoxMBR

	// PlatformFeeDefault is the factory-coded default. The admin may
	// have rotated this; FetchFactoryConfig returns the live value.
	PlatformFeeDefault uint64 = 200_000 // 0.2 ALGO

	// PlatformFeeMax is the contract-enforced ceiling on setClaimFee.
	PlatformFeeMax uint64 = 5_000_000 // 5 ALGO

	// MinClaimDuration is the contract's lower bound for committed
	// claims (deadline > 0). Open-ended claims (deadline == 0) are
	// unbounded.
	MinClaimDuration uint64 = 300        // 5 min
	MaxClaimDuration uint64 = 31_536_000 // 1 year
)

// childAccountFunding returns the ALGO the factory forwards to the
// child app at create time to fund base MBR + N opt-ins. Sized to the
// actual populated-slot count — paying for unused opt-ins would silently
// transfer the surplus to the claimee on settle via the child's
// close-remainder.
func childAccountFunding(populatedSlots uint64) uint64 {
	return globalMinBalance + populatedSlots*assetOptInMinBalance
}

// PlanCost decomposes the µAlgo cost of a single createClaim by category.
// Sum of fields equals the total pmt the creator must send to the factory
// (modulo per-txn fees, which are paid in the surrounding group).
type PlanCost struct {
	PlatformFee  uint64 // claim_fee (live factory value)
	LockedMBR    uint64 // factory's per-claim MBR (refunded on settle)
	ChildFunding uint64 // forwarded to child for opt-ins (refunded via close-remainder on settle/cancel)
	AlgoBundle   uint64 // escrowed ALGO, flows to claimee on claim / creator on cancel
}

// Total returns the pmt amount the creator must include in createClaim's
// payment txn (claim_fee + claimLockedAmount + childAccountFunding(N) +
// algoAmount). Matches the contract's verifyPayTxn amount check exactly.
func (c PlanCost) Total() uint64 {
	return c.PlatformFee + c.LockedMBR + c.ChildFunding + c.AlgoBundle
}

// CostFor computes the per-claim cost breakdown given a live platform
// fee. Pure function; safe to call without an algod connection.
func CostFor(populatedSlots, algoBundle, platformFee uint64) PlanCost {
	return PlanCost{
		PlatformFee:  platformFee,
		LockedMBR:    claimLockedAmount,
		ChildFunding: childAccountFunding(populatedSlots),
		AlgoBundle:   algoBundle,
	}
}
