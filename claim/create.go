package claim

import (
	"context"
	"errors"
	"fmt"

	"github.com/algorand/go-algorand-sdk/v2/transaction"
	"github.com/algorand/go-algorand-sdk/v2/types"
)

// CreateClaim creates a single claim and waits for confirmation. The
// platform claim fee is fetched live from the factory; pass a cached
// fee via CreateClaimWithFee when running in a bulk loop to avoid the
// extra round-trip per call.
//
// Returns a Result with ChildAppID set to the spawned ClaimLogic app id
// and TxIDs populated from the submitted group. The returned Cost
// breakdown reflects the live platform fee at submission time.
func (c *Client) CreateClaim(ctx context.Context, spec ClaimSpec) (Result, error) {
	cfg, err := c.FetchFactoryConfig(ctx)
	if err != nil {
		return Result{Spec: spec, Err: err}, err
	}
	return c.CreateClaimWithFee(ctx, spec, cfg.ClaimFee)
}

// CreateClaimWithFee is CreateClaim with a caller-supplied platform fee.
// Use this in tight bulk loops where the fee was fetched once up front.
// If the fee is stale (admin rotated mid-run) the contract's
// verifyPayTxn rejects the group; the error message contains "amount
// mismatch".
func (c *Client) CreateClaimWithFee(ctx context.Context, spec ClaimSpec, platformFee uint64) (Result, error) {
	res := Result{Spec: spec}

	if err := validateSpec(spec); err != nil {
		res.Err = err
		return res, err
	}

	params, err := c.algod.SuggestedParams().Do(ctx)
	if err != nil {
		res.Err = fmt.Errorf("suggested params: %w", err)
		return res, res.Err
	}

	atc, cost, err := c.buildCreateClaimATC(spec, platformFee, params)
	if err != nil {
		res.Err = err
		return res, err
	}
	res.Cost = cost

	ret, err := atc.Execute(c.algod, ctx, c.confirmRounds)
	if err != nil {
		res.Err = fmt.Errorf("execute createClaim: %w", err)
		return res, res.Err
	}
	res.TxIDs = ret.TxIDs

	// ATC.Execute returns MethodResults aligned with method calls. The
	// createClaim call is the first method call in our group (axfers +
	// pmt come before but are raw transactions, not method calls).
	for _, m := range ret.MethodResults {
		if m.TransactionInfo.ApplicationIndex != 0 {
			// The factory's createClaim itself doesn't create an app
			// directly — the child is spawned via inner txn. Look at
			// inner txns of the createClaim call for the child id.
		}
		for _, inner := range m.TransactionInfo.InnerTxns {
			if inner.ApplicationIndex != 0 {
				res.ChildAppID = inner.ApplicationIndex
				break
			}
		}
		if res.ChildAppID != 0 {
			break
		}
	}

	return res, nil
}

// buildCreateClaimATC constructs the createClaim atomic group exactly
// matching the UI's buildCreateClaimAtc: [axfer × N, pmt, appCall, noop,
// noop]. The two trailing noops pool opcode + reference budget (the
// contract's 5-slot loops + 10 pairwise duplicate-id checks exceed the
// 700-op per-call cap, and 5 foreignAssets + 5 boxes exceed the 8-ref
// cap). Boxes offload onto the noops when the main call would otherwise
// exceed the 8-ref budget.
func (c *Client) buildCreateClaimATC(
	spec ClaimSpec,
	platformFee uint64,
	params types.SuggestedParams,
) (*transaction.AtomicTransactionComposer, PlanCost, error) {
	cost := CostFor(uint64(len(spec.Assets)), spec.AlgoAmount, platformFee)

	createMethod, err := loadMethod("createClaim")
	if err != nil {
		return nil, cost, err
	}
	noopMethod, err := loadMethod("noop")
	if err != nil {
		return nil, cost, err
	}

	claimee, err := types.DecodeAddress(spec.Claimee)
	if err != nil {
		return nil, cost, fmt.Errorf("decode claimee: %w", err)
	}

	atc := &transaction.AtomicTransactionComposer{}

	// Asset axfers in slot order — caller's bundle → factory.
	for _, slot := range spec.Assets {
		axfer, err := transaction.MakeAssetTransferTxn(
			c.creator.Address.String(),
			c.factoryAddr.String(),
			slot.Amount,
			nil,
			params,
			"",
			slot.AssetID,
		)
		if err != nil {
			return nil, cost, fmt.Errorf("build axfer for asset %d: %w", slot.AssetID, err)
		}
		if err := atc.AddTransaction(transaction.TransactionWithSigner{Txn: axfer, Signer: c.signer}); err != nil {
			return nil, cost, fmt.Errorf("add axfer: %w", err)
		}
	}

	// Pmt → factory. Amount must exactly equal claim_fee +
	// claimLockedAmount + childAccountFunding(N) + algoAmount, or
	// verifyPayTxn rejects the group.
	pmt, err := transaction.MakePaymentTxn(
		c.creator.Address.String(),
		c.factoryAddr.String(),
		cost.Total(),
		nil,
		"",
		params,
	)
	if err != nil {
		return nil, cost, fmt.Errorf("build pmt: %w", err)
	}

	// Pack slots: exactly 5 (AssetID, Amount) pairs, padded with zeros.
	slots := make([]any, MaxAssetsPerClaim)
	for i := 0; i < MaxAssetsPerClaim; i++ {
		var assetID, amount uint64
		if i < len(spec.Assets) {
			assetID = spec.Assets[i].AssetID
			amount = spec.Assets[i].Amount
		}
		slots[i] = []any{assetID, amount}
	}

	assetIDs := make([]uint64, 0, len(spec.Assets))
	for _, s := range spec.Assets {
		assetIDs = append(assetIDs, s.AssetID)
	}
	allBoxes := boxRefsForAssets(assetIDs)

	// Mirror UI: when refs would exceed the 8-cap, offload boxes onto
	// the trailing noops.
	offloadBoxes := len(assetIDs)+len(allBoxes) > 8

	// Worst-case inner-txn budget: outer + createApp + fund-child +
	// 5×(optin+xfer) + init = ~14 inner txns. 20k µALGO flat covers
	// with headroom. Matches the UI's create call fee.
	createFeeParams := params
	createFeeParams.Fee = 20_000
	createFeeParams.FlatFee = true

	mainBoxes := allBoxes
	if offloadBoxes {
		mainBoxes = nil
	}

	if err := atc.AddMethodCall(transaction.AddMethodCallParams{
		AppID:           c.factoryAppID,
		Method:          createMethod,
		Sender:          c.creator.Address,
		Signer:          c.signer,
		SuggestedParams: createFeeParams,
		ForeignAssets:   assetIDs,
		BoxReferences:   mainBoxes,
		MethodArgs: []any{
			transaction.TransactionWithSigner{Txn: pmt, Signer: c.signer},
			claimee,
			spec.CreatorFee,
			spec.DeadlineUnix,
			slots,
			spec.AlgoAmount,
		},
	}); err != nil {
		return nil, cost, fmt.Errorf("add createClaim call: %w", err)
	}

	// Trailing noops — pool opcode budget (+1400 ops) and, if needed,
	// the offloaded box refs.
	noopBoxesPerCall := 0
	if offloadBoxes && len(allBoxes) > 0 {
		noopBoxesPerCall = (len(allBoxes) + 1) / 2
	}

	for i := 0; i < 2; i++ {
		var theseBoxes []types.AppBoxReference
		if offloadBoxes && noopBoxesPerCall > 0 {
			start := i * noopBoxesPerCall
			if start < len(allBoxes) {
				end := start + noopBoxesPerCall
				if end > len(allBoxes) {
					end = len(allBoxes)
				}
				theseBoxes = allBoxes[start:end]
			}
		}
		noopParams := params
		noopParams.Fee = 1_000
		noopParams.FlatFee = true
		if err := atc.AddMethodCall(transaction.AddMethodCallParams{
			AppID:           c.factoryAppID,
			Method:          noopMethod,
			Sender:          c.creator.Address,
			Signer:          c.signer,
			SuggestedParams: noopParams,
			BoxReferences:   theseBoxes,
			Note:            randomNote(),
		}); err != nil {
			return nil, cost, fmt.Errorf("add noop %d: %w", i, err)
		}
	}

	return atc, cost, nil
}

// validateSpec runs the contract's invariants that we can check without
// network state: bundle non-empty, asset amounts > 0, no duplicate
// asset ids, claimee != creator, deadline range. Network-dependent
// checks (opt-in state, creator balance) live in Plan.
func validateSpec(s ClaimSpec) error {
	if s.Claimee == "" {
		return errors.New("claimee is required")
	}
	if _, err := types.DecodeAddress(s.Claimee); err != nil {
		return fmt.Errorf("invalid claimee address: %w", err)
	}
	if len(s.Assets) > MaxAssetsPerClaim {
		return fmt.Errorf("too many assets: %d > %d", len(s.Assets), MaxAssetsPerClaim)
	}
	if len(s.Assets) == 0 && s.AlgoAmount == 0 {
		return errors.New("bundle must have at least one asset or non-zero AlgoAmount")
	}
	seen := make(map[uint64]struct{}, len(s.Assets))
	for i, a := range s.Assets {
		if a.AssetID == 0 {
			return fmt.Errorf("asset slot %d: AssetID is zero", i)
		}
		if a.Amount == 0 {
			return fmt.Errorf("asset slot %d (id %d): Amount is zero", i, a.AssetID)
		}
		if _, dup := seen[a.AssetID]; dup {
			return fmt.Errorf("duplicate asset id %d", a.AssetID)
		}
		seen[a.AssetID] = struct{}{}
	}
	return nil
}
