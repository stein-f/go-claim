package claim

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/algorand/go-algorand-sdk/v2/transaction"
	"github.com/algorand/go-algorand-sdk/v2/types"
)

// IsOptedIn reports whether the factory has been opted into the given
// asset. Implemented by probing the per-asset state box — present iff
// the factory has called optin and not yet closeOptin'd.
func (c *Client) IsOptedIn(ctx context.Context, assetID uint64) (bool, error) {
	_, err := c.algod.GetApplicationBoxByName(c.factoryAppID, assetStateBoxName(assetID)).Do(ctx)
	if err == nil {
		return true, nil
	}
	// algod returns 404 for missing boxes; the SDK surfaces it as an
	// error string. We don't pattern-match on the error message —
	// instead, any error is treated as "not opted in", and the caller
	// gets a clean fallback. Network errors will surface again on the
	// follow-up optin attempt with a clearer message.
	return false, nil
}

// Optin opts the factory into a single asset and returns the confirmed
// txn id. Idempotent — if the asset is already opted in, returns ("",
// nil) without sending a txn.
//
// The submitting account funds the opt-in MBR (OptinPmt µAlgo) and is
// recorded as the payer on the factory's per-asset state box. closeOptin
// later refunds this exact account when the asset's claim count drops
// to zero.
func (c *Client) Optin(ctx context.Context, assetID uint64) (string, error) {
	already, err := c.IsOptedIn(ctx, assetID)
	if err != nil {
		return "", err
	}
	if already {
		return "", nil
	}

	params, err := c.algod.SuggestedParams().Do(ctx)
	if err != nil {
		return "", fmt.Errorf("suggested params: %w", err)
	}

	method, err := loadMethod("optin")
	if err != nil {
		return "", err
	}

	pmtTxn, err := transaction.MakePaymentTxn(
		c.creator.Address.String(),
		c.factoryAddr.String(),
		OptinPmt,
		nil,
		"",
		params,
	)
	if err != nil {
		return "", fmt.Errorf("build optin pmt: %w", err)
	}

	// Outer 1k + inner asset opt-in 1k = 2k µAlgo flat.
	innerFeeParams := params
	innerFeeParams.Fee = 2_000
	innerFeeParams.FlatFee = true

	atc := transaction.AtomicTransactionComposer{}
	if err := atc.AddMethodCall(transaction.AddMethodCallParams{
		AppID:           c.factoryAppID,
		Method:          method,
		Sender:          c.creator.Address,
		Signer:          c.signer,
		SuggestedParams: innerFeeParams,
		MethodArgs: []any{
			transaction.TransactionWithSigner{Txn: pmtTxn, Signer: c.signer},
			c.creator.Address,
			assetID,
		},
		ForeignAssets: []uint64{assetID},
		BoxReferences: boxRefsForAssets([]uint64{assetID}),
		Note:          randomNote(),
	}); err != nil {
		return "", fmt.Errorf("add optin call: %w", err)
	}

	ret, err := atc.Execute(c.algod, ctx, c.confirmRounds)
	if err != nil {
		return "", fmt.Errorf("execute optin: %w", err)
	}
	if len(ret.TxIDs) == 0 {
		return "", nil
	}
	return ret.TxIDs[0], nil
}

// EnsureOptins opts the factory into each asset id, skipping any that
// are already opted in. Used as a pre-step before BulkCreate so the
// createClaim group txns don't bounce on missing opt-ins.
//
// Errors are non-fatal per-asset: a failed opt-in returns the first
// error after attempting all. To stop on first error, call Optin in a
// loop instead.
func (c *Client) EnsureOptins(ctx context.Context, assetIDs []uint64) error {
	seen := make(map[uint64]struct{}, len(assetIDs))
	var firstErr error
	for _, id := range assetIDs {
		if id == 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if _, err := c.Optin(ctx, id); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("optin asset %d: %w", id, err)
		}
	}
	return firstErr
}

// CloseOptin tears down the factory's opt-in for an asset. The recorded
// payer (whoever funded the original optin) receives the MBR refund.
// Permissionless: anyone can call, but the refund only ever goes to the
// recorded payer. Reverts if any live claim still references the asset.
func (c *Client) CloseOptin(ctx context.Context, assetID uint64) (string, error) {
	params, err := c.algod.SuggestedParams().Do(ctx)
	if err != nil {
		return "", fmt.Errorf("suggested params: %w", err)
	}
	method, err := loadMethod("closeOptin")
	if err != nil {
		return "", err
	}

	box, err := c.algod.GetApplicationBoxByName(c.factoryAppID, assetStateBoxName(assetID)).Do(ctx)
	if err != nil {
		return "", fmt.Errorf("asset %d not opted in: %w", assetID, err)
	}
	payer, err := decodePayerFromBox(box.Value)
	if err != nil {
		return "", fmt.Errorf("decode box for asset %d: %w", assetID, err)
	}

	// Outer 1k + inner axfer close-out 1k + inner pmt refund 1k +
	// the inner axfer 0-amount carry → 4k µAlgo flat covers the worst
	// case (matches the UI's buildCloseOptinAtc fee).
	feeParams := params
	feeParams.Fee = 4_000
	feeParams.FlatFee = true

	atc := transaction.AtomicTransactionComposer{}
	if err := atc.AddMethodCall(transaction.AddMethodCallParams{
		AppID:           c.factoryAppID,
		Method:          method,
		Sender:          c.creator.Address,
		Signer:          c.signer,
		SuggestedParams: feeParams,
		MethodArgs:      []any{assetID},
		ForeignAssets:   []uint64{assetID},
		ForeignAccounts: []string{payer},
		BoxReferences:   boxRefsForAssets([]uint64{assetID}),
		Note:            randomNote(),
	}); err != nil {
		return "", fmt.Errorf("add closeOptin call: %w", err)
	}
	ret, err := atc.Execute(c.algod, ctx, c.confirmRounds)
	if err != nil {
		return "", fmt.Errorf("execute closeOptin: %w", err)
	}
	if len(ret.TxIDs) == 0 {
		return "", nil
	}
	return ret.TxIDs[0], nil
}

// decodePayerFromBox extracts the 32-byte address prefix from an
// AssetState box value. Layout: address (32 bytes) || claimCount (uint64).
func decodePayerFromBox(value []byte) (string, error) {
	if len(value) < 32 {
		return "", fmt.Errorf("box value too short: %d bytes", len(value))
	}
	var addr types.Address
	copy(addr[:], value[:32])
	return addr.String(), nil
}

// randomNote is the 8-byte note we attach to optin / noop calls. Without
// it, two same-sender same-method calls in the same atomic group would
// hash to identical transaction ids and the second one would be rejected.
func randomNote() []byte {
	out := make([]byte, 8)
	_, _ = rand.Read(out)
	return out
}
