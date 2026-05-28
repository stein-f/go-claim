package claim

import (
	"context"
	"fmt"

	"github.com/algorand/go-algorand-sdk/v2/transaction"
	"github.com/algorand/go-algorand-sdk/v2/types"
)

// SetClaimFee updates the factory's platform claim fee — the µALGO every
// createClaim must pay on top of MBR. Admin-only: the configured creator
// must be the factory's current admin or the contract reverts. Takes
// effect immediately; in-flight bulk runs that cached the old fee will
// start failing verifyPayTxn until they re-read it. Returns the confirmed
// txid.
func (c *Client) SetClaimFee(ctx context.Context, fee uint64) (string, error) {
	return c.callAdminMethod(ctx, "setClaimFee", []any{fee})
}

// SetFeeRecipient updates the account that collects platform fees and
// withdrawn balances. Admin-only. Returns the confirmed txid.
func (c *Client) SetFeeRecipient(ctx context.Context, recipient string) (string, error) {
	addr, err := types.DecodeAddress(recipient)
	if err != nil {
		return "", fmt.Errorf("decode recipient address: %w", err)
	}
	return c.callAdminMethod(ctx, "setFeeRecipient", []any{addr})
}

// SetAdmin transfers factory admin rights to a new account. Admin-only —
// once rotated, the previous admin (and a Client configured with it) can
// no longer call the set* methods. Returns the confirmed txid.
func (c *Client) SetAdmin(ctx context.Context, newAdmin string) (string, error) {
	addr, err := types.DecodeAddress(newAdmin)
	if err != nil {
		return "", fmt.Errorf("decode admin address: %w", err)
	}
	return c.callAdminMethod(ctx, "setAdmin", []any{addr})
}

// callAdminMethod runs a single admin ABI call (setAdmin, setFeeRecipient,
// setClaimFee) from the configured creator. These methods spawn no inner
// txns, so the default suggested-params min fee suffices.
func (c *Client) callAdminMethod(ctx context.Context, methodName string, args []any) (string, error) {
	params, err := c.algod.SuggestedParams().Do(ctx)
	if err != nil {
		return "", fmt.Errorf("suggested params: %w", err)
	}
	method, err := loadMethod(methodName)
	if err != nil {
		return "", err
	}

	atc := transaction.AtomicTransactionComposer{}
	if err := atc.AddMethodCall(transaction.AddMethodCallParams{
		AppID:           c.factoryAppID,
		Method:          method,
		Sender:          c.creator.Address,
		Signer:          c.signer,
		SuggestedParams: params,
		MethodArgs:      args,
	}); err != nil {
		return "", fmt.Errorf("add %s call: %w", methodName, err)
	}
	ret, err := atc.Execute(c.algod, ctx, c.confirmRounds)
	if err != nil {
		return "", fmt.Errorf("execute %s: %w", methodName, err)
	}
	if len(ret.TxIDs) == 0 {
		return "", nil
	}
	return ret.TxIDs[0], nil
}
